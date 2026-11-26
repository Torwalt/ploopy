package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
)

func transcriptPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "session.jsonl")
}

func appendTranscript(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(text); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	appendTranscript(t, path, strings.Join(lines, "\n")+"\n")
}

// followTranscript starts the reader and guarantees it stops with the test.
func followTranscript(t *testing.T, path string) (*Transcript, context.CancelFunc) {
	t.Helper()
	transcript := NewTranscript(TranscriptOptions{Path: path, SessionID: "session-1"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- transcript.Follow(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Follow did not return")
		}
	})
	return transcript, cancel
}

func collectUntilText(t *testing.T, events <-chan harness.Event, text string) []harness.Event {
	t.Helper()
	var seen []harness.Event
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatalf("events closed before %q; saw %+v", text, seen)
			}
			seen = append(seen, event)
			if event.Kind == harness.EventText && strings.Contains(event.Text, text) {
				return seen
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %q; saw %+v", text, seen)
		}
	}
}

func countText(events []harness.Event, text string) int {
	count := 0
	for _, event := range events {
		if event.Kind == harness.EventText && event.Text == text {
			count++
		}
	}
	return count
}

func messageText(text string) string {
	return `{"type":"text","text":` + fmt.Sprintf("%q", text) + `}`
}

func nativeText(uuid, messageID string, input, output int, text string) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"sessionId":"session-1","requestId":"req_%s","apiBlockIndex":0,`+
		`"message":{"id":%q,"usage":{"input_tokens":%d,"output_tokens":%d},"content":[%s]}}`,
		uuid, messageID, messageID, input, output, messageText(text))
}

func nativeBlock(uuid, messageID string, index, input, output int, block string) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"sessionId":"session-1","requestId":"req_%s","apiBlockIndex":%d,`+
		`"message":{"id":%q,"usage":{"input_tokens":%d,"output_tokens":%d},"content":[%s]}}`,
		uuid, messageID, index, messageID, input, output, block)
}

// The transcript is created after the child starts, and an empty directory is
// what a reader first sees.
func TestTranscriptWaitsForAFileCreatedAfterStart(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	time.Sleep(100 * time.Millisecond)
	writeTranscript(t, path, nativeText("u1", "msg_1", 10, 5, "delayed"))

	events := collectUntilText(t, transcript.Events(), "delayed")
	if got := countText(events, "delayed"); got != 1 {
		t.Fatalf("%d text events, want 1", got)
	}
	if want := (harness.Tokens{Input: 10, Output: 5}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
}

// A record may be larger than one read and may arrive in pieces.
func TestTranscriptReadsALargeRecordSplitAcrossWrites(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	text := strings.Repeat("ä", 100_000)
	line := nativeText("u1", "msg_1", 1, 1, text)
	cut := len(line) / 2
	appendTranscript(t, path, line[:cut])
	time.Sleep(100 * time.Millisecond)
	appendTranscript(t, path, line[cut:]+"\n")

	events := collectUntilText(t, transcript.Events(), "ä")
	for _, event := range events {
		if event.Kind != harness.EventText {
			continue
		}
		if event.Text != text {
			t.Fatalf("text length %d, want %d", len(event.Text), len(text))
		}
		return
	}
	t.Fatal("the large record produced no text")
}

// One API response is written as several records, each naming the same
// message and carrying the same usage. The blocks are all kept; the usage is
// not added once per record, nor again when the records are replayed.
func TestRepeatedMessageUsageIsCountedOnce(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	records := []string{
		nativeBlock("u1", "msg_1", 0, 10, 2, messageText("one")),
		nativeBlock("u2", "msg_1", 1, 10, 2, messageText("two")),
		nativeBlock("u3", "msg_1", 2, 10, 2, `{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"echo hi"}}`),
	}
	writeTranscript(t, path, append(records, records...)...)
	events := collectUntilText(t, transcript.Events(), "two")
	if got := countText(events, "one"); got != 1 {
		t.Fatalf("text one seen %d times", got)
	}
	if got := countText(events, "two"); got != 1 {
		t.Fatalf("text two seen %d times", got)
	}
	if want := (harness.Tokens{Input: 10, Output: 2}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}

	// A later response is still counted, so the reader did not simply stop
	// noticing usage.
	writeTranscript(t, path, nativeText("u4", "msg_2", 3, 1, "tail"))
	events = collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "one") + countText(events, "two"); got != 0 {
		t.Fatalf("the replay was emitted again: %+v", events)
	}
	if want := (harness.Tokens{Input: 13, Output: 3}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
}

func TestToolCallsStartAndFinish(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	writeTranscript(t, path,
		`{"type":"assistant","uuid":"u1","sessionId":"session-1","timestamp":"2026-11-26T10:00:00Z",`+
			`"requestId":"r1","apiBlockIndex":0,"message":{"id":"msg_1","usage":{"input_tokens":1,"output_tokens":1},`+
			`"content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"session-1","timestamp":"2026-11-26T10:00:02Z",`+
			`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}`,
		`{"type":"user","uuid":"u3","sessionId":"session-1","timestamp":"2026-11-26T10:00:03Z",`+
			`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_unknown","content":"ok"}]}}`,
		nativeText("u4", "msg_2", 1, 1, "tail"),
	)

	events := collectUntilText(t, transcript.Events(), "tail")
	var uses, done []harness.Event
	for _, event := range events {
		switch event.Kind {
		case harness.EventToolUse:
			uses = append(uses, event)
		case harness.EventToolDone:
			done = append(done, event)
		}
	}
	if len(uses) != 1 || uses[0].Tool != "Bash" || !strings.Contains(uses[0].Text, "go test") {
		t.Fatalf("tool uses %+v", uses)
	}
	if len(done) != 1 || done[0].Tool != "Bash" || done[0].Text != uses[0].Text {
		t.Fatalf("tool completions %+v", done)
	}
	if done[0].Took != 2*time.Second {
		t.Fatalf("tool ran %v, want 2s", done[0].Took)
	}
}

// A subagent's records are part of the same transcript. Its usage is included
// once, and replaying a record does not add it again.
func TestSubagentUsageIsCountedOnce(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	subagent := fmt.Sprintf(`{"type":"assistant","uuid":"u2","sessionId":"session-1","isSidechain":true,`+
		`"agentId":"agent-1","requestId":"r2","apiBlockIndex":0,"message":{"id":"msg_2",`+
		`"usage":{"input_tokens":2,"output_tokens":3},"content":[%s]}}`, messageText("sub"))
	writeTranscript(t, path,
		nativeText("u1", "msg_1", 10, 5, "main"),
		subagent,
		subagent,
		nativeText("u3", "msg_3", 1, 1, "tail"),
	)

	events := collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "main"); got != 1 {
		t.Fatalf("main text seen %d times", got)
	}
	if got := countText(events, "sub"); got != 1 {
		t.Fatalf("subagent text seen %d times", got)
	}
	if want := (harness.Tokens{Input: 13, Output: 9}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
}

// Compaction preserves earlier messages in the transcript. Their identities
// are unchanged, so nothing is counted or emitted twice.
func TestCompactionDoesNotCountReplayedHistoryTwice(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	old := nativeText("u1", "msg_1", 10, 5, "old")
	writeTranscript(t, path,
		old,
		`{"type":"system","subtype":"compact_boundary","uuid":"u2","sessionId":"session-1",`+
			`"compactMetadata":{"trigger":"auto","preTokens":1000,"postTokens":200}}`,
		`{"type":"user","uuid":"u3","sessionId":"session-1","isCompactSummary":true,`+
			`"message":{"role":"user","content":[{"type":"text","text":"summary of old"}]}}`,
		old,
		nativeText("u4", "msg_2", 7, 2, "new"),
		nativeText("u5", "msg_3", 1, 1, "tail"),
	)

	events := collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "old"); got != 1 {
		t.Fatalf("old text seen %d times", got)
	}
	if got := countText(events, "summary of old"); got != 0 {
		t.Fatalf("the compaction summary was emitted as agent text")
	}
	if want := (harness.Tokens{Input: 18, Output: 8}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
}

// A malformed complete record becomes a degradation note; an unknown type is
// ignored. A trailing record without its newline waits rather than being
// decoded half-written.
func TestMalformedAndIncompleteRecordsAreTolerated(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	writeTranscript(t, path,
		"not a record",
		`{"type":"assistant",`,
		`{"type":"a-future-record","payload":{"anything":true}}`,
	)
	appendTranscript(t, path, `{"type":"assistant","uuid":"u2","sessionId":"session-1","requestId":"r2","apiBlockIndex":0,`+
		`"message":{"id":"msg_2","usage":{"input_tokens":4,"output_tokens":1},"content":[{"type":"text","text":"tail"`)

	time.Sleep(100 * time.Millisecond)
	select {
	case event := <-transcript.Events():
		t.Fatalf("an incomplete record was decoded: %+v", event)
	default:
	}

	appendTranscript(t, path, `}]}}`+"\n")
	events := collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "tail"); got != 1 {
		t.Fatalf("tail seen %d times", got)
	}
	if notes := strings.Join(transcript.Notes(), "\n"); !strings.Contains(notes, "did not decode") {
		t.Fatalf("notes %v", transcript.Notes())
	}
	if want := (harness.Tokens{Input: 4, Output: 1}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
}

// A transcript file is per session, but a copied or shared file must not leak
// another session's work into this outcome.
func TestAnotherSessionsRecordsAreIgnored(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	foreign := strings.Replace(nativeText("u1", "msg_1", 10, 5, "foreign"), `"sessionId":"session-1"`, `"sessionId":"other"`, 1)
	writeTranscript(t, path,
		foreign,
		nativeText("u2", "msg_2", 1, 1, "tail"),
	)

	events := collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "foreign"); got != 0 {
		t.Fatalf("another session's text was emitted %d times", got)
	}
	if want := (harness.Tokens{Input: 1, Output: 1}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
	if notes := strings.Join(transcript.Notes(), "\n"); !strings.Contains(notes, "another session") {
		t.Fatalf("notes %v", transcript.Notes())
	}
}

// Follow promises to close Events on every return, including the early one for
// a path that names no transcript.
func TestFollowClosesEventsWhenItReturnsForABlankPath(t *testing.T) {
	transcript := NewTranscript(TranscriptOptions{Path: "   "})
	if err := transcript.Follow(context.Background()); err == nil {
		t.Fatal("a blank path was followed")
	}
	select {
	case event, ok := <-transcript.Events():
		if ok {
			t.Fatalf("events channel stayed open; got %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("events channel was not closed")
	}
}

// A record that outgrows the bound is discarded as its bytes arrive, so the
// pending buffer never holds more than the bound. Only the record ending on
// the next newline is decoded.
func TestOverlongRecordIsDiscardedAsItsBytesArrive(t *testing.T) {
	record := transcriptRecord{max: 64}
	chunk := []byte(strings.Repeat("x", 24))
	drops := 0
	for i := 0; i < 8; i++ {
		_, dropped := record.write(chunk)
		if dropped {
			drops++
		}
		if len(record.pending) > record.max {
			t.Fatalf("pending held %d bytes with a %d-byte bound", len(record.pending), record.max)
		}
	}
	if drops != 1 {
		t.Fatalf("the overlong record was dropped %d times, want once", drops)
	}
	lines, _ := record.write([]byte("\ntail\n"))
	if len(lines) != 1 || string(lines[0]) != "tail" {
		t.Fatalf("the record after the dropped one: %q", lines)
	}
}

// The whole reader drops an overlong record once, emits no text from it, and
// still decodes the record that follows its newline.
func TestOverlongRecordIsDroppedOnceAndTheNextIsDecoded(t *testing.T) {
	previous := transcriptMaxRecord
	transcriptMaxRecord = 1 << 10
	t.Cleanup(func() { transcriptMaxRecord = previous })

	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)

	overlong := strings.Repeat("x", transcriptMaxRecord*8)
	for start := 0; start < len(overlong); start += transcriptMaxRecord / 2 {
		end := start + transcriptMaxRecord/2
		if end > len(overlong) {
			end = len(overlong)
		}
		appendTranscript(t, path, overlong[start:end])
		time.Sleep(20 * time.Millisecond)
	}

	writeTranscript(t, path,
		"",
		nativeText("u1", "msg_1", 1, 1, "after"),
	)

	events := collectUntilText(t, transcript.Events(), "after")
	for _, event := range events {
		if event.Kind == harness.EventText && strings.Contains(event.Text, "xxxx") {
			t.Fatalf("the dropped record was emitted: %q", event.Text)
		}
	}
	dropped := 0
	for _, note := range transcript.Notes() {
		if strings.Contains(note, "dropped") {
			dropped++
		}
	}
	if dropped != 1 {
		t.Fatalf("the overlong record was noted %d times: %v", dropped, transcript.Notes())
	}
}

func TestCancellingTheTranscriptTailingReturns(t *testing.T) {
	path := transcriptPath(t)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	transcript := NewTranscript(TranscriptOptions{Path: path})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- transcript.Follow(ctx) }()

	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Follow returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Follow did not return after cancellation")
	}
	if event, ok := <-transcript.Events(); ok {
		t.Fatalf("events channel stayed open; got %+v", event)
	}
}

// Cancellation must also release a reader blocked because nobody is draining
// its events.
func TestCancellingWhileEventsAreBackpressuredReturns(t *testing.T) {
	path := transcriptPath(t)
	var records []string
	for i := 0; i < 200; i++ {
		records = append(records, nativeText(fmt.Sprintf("u%d", i), fmt.Sprintf("msg_%d", i), 1, 1, fmt.Sprintf("line %d", i)))
	}
	writeTranscript(t, path, records...)

	transcript := NewTranscript(TranscriptOptions{Path: path})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- transcript.Follow(ctx) }()

	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Follow stayed blocked on events")
	}
}

// The Stop hook may carry the last message before the transcript flushes it.
// It is a fallback, not a second copy.
func TestFinalMessageIsAFallbackWithoutDuplicatingTranscriptText(t *testing.T) {
	transcript := NewTranscript(TranscriptOptions{Path: transcriptPath(t)})
	transcript.Final("The unit is done.\n\nDONE")
	if marker, _ := harness.ParseMarker(transcript.Text()); marker != harness.Done {
		t.Fatalf("marker %q from %q", marker, transcript.Text())
	}
	before := len(transcript.Said())
	transcript.Final("The unit is done.\n\nDONE")
	if after := len(transcript.Said()); after != before {
		t.Fatalf("the final message was retained twice: %v", transcript.Said())
	}
}

// A record that reaches the transcript after the final message is still
// drained, and its text is not repeated in the marker fallback.
func TestAWriteAfterTheFinalMessageIsStillDrained(t *testing.T) {
	path := transcriptPath(t)
	transcript, _ := followTranscript(t, path)
	transcript.Final("The unit is done.\n\nDONE")

	writeTranscript(t, path,
		nativeText("u1", "msg_1", 10, 5, "The unit is done.\n\nDONE"),
		nativeText("u2", "msg_2", 2, 1, "tail"),
	)

	events := collectUntilText(t, transcript.Events(), "tail")
	if got := countText(events, "The unit is done.\n\nDONE"); got != 0 {
		t.Fatalf("the flushed final message was emitted again: %d", got)
	}
	if want := (harness.Tokens{Input: 12, Output: 6}); transcript.Tokens() != want {
		t.Fatalf("tokens %+v, want %+v", transcript.Tokens(), want)
	}
	if !strings.Contains(transcript.Text(), "tail") || !strings.Contains(transcript.Text(), "DONE") {
		t.Fatalf("fallback text %q", transcript.Text())
	}
}

// The path comes from hook data, never from re-encoding Claude's cwd.
func TestTranscriptPathComesFromTheSessionStartHook(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	path := transcriptPath(t)
	forward(t, collector, collector.token, `{"hook_event_name":"SessionStart","session_id":"session-1",`+
		`"source":"startup","transcript_path":"`+path+`","cwd":"/work"}`)

	got, ok := TranscriptPath(collector.Accepted())
	if !ok || got != path {
		t.Fatalf("transcript path %q, %v; want %q", got, ok, path)
	}
	if _, ok := TranscriptPath(nil); ok {
		t.Fatal("a session with no SessionStart named a transcript")
	}
}
