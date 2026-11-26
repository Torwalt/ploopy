package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
)

const (
	// transcriptPoll is how often a tail that has reached EOF looks again.
	transcriptPoll = 25 * time.Millisecond
)

// transcriptMaxRecord bounds a record held while waiting for its newline. It is
// a variable so tests can shorten the bound.
var transcriptMaxRecord = 64 << 20

// TranscriptOptions configure the reader of one native session transcript.
// Path is the transcript a SessionStart hook named; it may not exist yet.
type TranscriptOptions struct {
	Path      string
	SessionID string
}

// Transcript follows Claude Code's own JSONL transcript and turns it into the
// events the rest of ploopy understands. It is separate from the print
// adapter's stream-json framing: the native records are shaped differently and
// may be split across writes or appended long after startup.
type Transcript struct {
	opts   TranscriptOptions
	events chan harness.Event
	closed chan struct{}
	once   sync.Once

	mu          sync.Mutex
	drift       harness.Drift
	tokens      harness.Tokens
	said        []string
	final       map[string]struct{}
	usageSeen   map[string]struct{}
	blocksSeen  map[string]struct{}
	recordsSeen map[string]struct{}
	calls       map[string]call
}

// NewTranscript reads path, whose records are decoded once each.
func NewTranscript(opts TranscriptOptions) *Transcript {
	return &Transcript{
		opts:        opts,
		events:      make(chan harness.Event, 64),
		closed:      make(chan struct{}),
		final:       map[string]struct{}{},
		usageSeen:   map[string]struct{}{},
		blocksSeen:  map[string]struct{}{},
		recordsSeen: map[string]struct{}{},
		calls:       map[string]call{},
	}
}

// Events is the decoded observations. It is closed when Follow returns.
func (t *Transcript) Events() <-chan harness.Event { return t.events }

// Close stops a following reader. It is safe to call more than once.
func (t *Transcript) Close() {
	t.once.Do(func() { close(t.closed) })
}

// Tokens is the distinct usage observed so far. A repeated message counts once.
func (t *Transcript) Tokens() harness.Tokens {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tokens
}

// Said is the assistant text observed so far, in order.
func (t *Transcript) Said() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.said...)
}

// Text joins the assistant's retained text, for the marker fallback.
func (t *Transcript) Text() string { return strings.Join(t.Said(), "\n") }

// Notes is what could not be read, for the outcome's degradation notes.
func (t *Transcript) Notes() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.drift.Notes()
}

// Final records the last message a Stop hook reported. A final message can
// reach the hook before it is flushed to the transcript; keeping it lets the
// caller read a marker without waiting for a record that may never arrive.
func (t *Transcript) Final(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, known := t.final[text]; known {
		return
	}
	t.final[text] = struct{}{}
	for _, said := range t.said {
		if said == text {
			return
		}
	}
	t.said = append(t.said, text)
}

// TranscriptPath names the transcript a SessionStart hook reported. Claude's
// own hook data is the only reliable source; recreating its cwd encoding would
// break whenever that encoding changes.
func TranscriptPath(hooks []Hook) (string, bool) {
	for _, hook := range hooks {
		if hook.Event == "SessionStart" && strings.TrimSpace(hook.TranscriptPath) != "" {
			return hook.TranscriptPath, true
		}
	}
	return "", false
}

// transcriptLine is the subset of a native record the reader uses. Fields it
// does not name are ignored.
type transcriptLine struct {
	Type         string `json:"type"`
	Subtype      string `json:"subtype"`
	UUID         string `json:"uuid"`
	SessionID    string `json:"sessionId"`
	SessionSnake string `json:"session_id"`
	RequestID    string `json:"requestId"`
	Timestamp    string `json:"timestamp"`

	// APIBlockIndex is which content block of one API response this record
	// carries. A response arrives as several records sharing message.id.
	APIBlockIndex *int `json:"apiBlockIndex"`

	IsSidechain               bool `json:"isSidechain"`
	IsCompactSummary          bool `json:"isCompactSummary"`
	IsVisibleInTranscriptOnly bool `json:"isVisibleInTranscriptOnly"`
	IsMeta                    bool `json:"isMeta"`

	AgentID string          `json:"agentId"`
	Message json.RawMessage `json:"message"`
}

type transcriptMessage struct {
	ID      string          `json:"id"`
	Usage   json.RawMessage `json:"usage"`
	Content json.RawMessage `json:"content"`
}

type transcriptBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

// Follow tails the transcript until ctx is cancelled or Close is called. A
// missing file is waited for; a record that has not received its newline is
// kept until the rest arrives.
func (t *Transcript) Follow(ctx context.Context) error {
	defer close(t.events)
	if strings.TrimSpace(t.opts.Path) == "" {
		return errors.New("claude transcript: no path")
	}

	var file *os.File
	defer func() {
		if file != nil {
			file.Close()
		}
	}()

	record := transcriptRecord{max: transcriptMaxRecord}
	chunk := make([]byte, 64*1024)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.closed:
			return nil
		default:
		}

		if file == nil {
			opened, err := os.Open(t.opts.Path)
			if err != nil {
				if os.IsNotExist(err) {
					again, waitErr := t.wait(ctx)
					if !again {
						return waitErr
					}
					continue
				}
				t.note("transcript could not be read: " + err.Error())
				return err
			}
			file = opened
		}

		n, err := file.Read(chunk)
		if n > 0 {
			lines, dropped := record.write(chunk[:n])
			if dropped {
				t.note(fmt.Sprintf("a transcript record larger than %d bytes was dropped", transcriptMaxRecord))
			}
			for _, line := range lines {
				if !t.observe(ctx, line) {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return nil
				}
			}
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			t.note("transcript could not be read: " + err.Error())
			return err
		}
		again, waitErr := t.wait(ctx)
		if !again {
			return waitErr
		}
	}
}

// transcriptRecord assembles newline-terminated records from reads. While a
// record is being dropped its bytes are discarded as they arrive, so pending
// never holds more than max bytes of it.
type transcriptRecord struct {
	pending  []byte
	dropping bool
	max      int
}

// write adds one read's bytes and returns the records it completed. A record
// that outgrows max is dropped once and reported; a record ending on its
// newline in a later read is decoded normally.
func (r *transcriptRecord) write(chunk []byte) (lines [][]byte, dropped bool) {
	for len(chunk) > 0 {
		if r.dropping {
			newline := bytes.IndexByte(chunk, '\n')
			if newline < 0 {
				return lines, dropped
			}
			r.dropping = false
			chunk = chunk[newline+1:]
			continue
		}
		newline := bytes.IndexByte(chunk, '\n')
		if newline < 0 {
			if len(r.pending)+len(chunk) > r.max {
				r.pending = nil
				r.dropping = true
				dropped = true
				return lines, dropped
			}
			r.pending = append(r.pending, chunk...)
			return lines, dropped
		}
		line := chunk[:newline]
		if len(r.pending) > 0 {
			line = append(r.pending, line...)
			r.pending = nil
		}
		lines = append(lines, line)
		chunk = chunk[newline+1:]
	}
	return lines, dropped
}

// wait sleeps until the next poll, unless the reader is stopped.
func (t *Transcript) wait(ctx context.Context) (bool, error) {
	timer := time.NewTimer(transcriptPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-t.closed:
		return false, nil
	case <-timer.C:
		return true, nil
	}
}

// observe decodes one complete JSONL record.
func (t *Transcript) observe(ctx context.Context, raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return true
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		if harness.Structured(string(raw)) {
			t.undecoded("a transcript record", err)
		}
		return true
	}
	switch head.Type {
	case "assistant":
		return t.assistant(ctx, raw)
	case "user":
		return t.toolResults(ctx, raw)
	default:
		// system, summary, progress, cost-state and the rest are not agent
		// content; compaction is handled by the record identities below.
		return true
	}
}

func (t *Transcript) assistant(ctx context.Context, raw []byte) bool {
	var record transcriptLine
	if err := json.Unmarshal(raw, &record); err != nil {
		t.undecoded("an assistant record", err)
		return true
	}
	if t.foreign(record) {
		t.note("a transcript record for another session was ignored")
		return true
	}
	var message transcriptMessage
	if len(record.Message) == 0 || json.Unmarshal(record.Message, &message) != nil {
		t.undecoded("an assistant message", errors.New("no message object"))
		return true
	}
	var blocks []transcriptBlock
	if err := json.Unmarshal(message.Content, &blocks); err != nil {
		t.undecoded("an assistant content", err)
		return true
	}

	var events []harness.Event
	t.mu.Lock()
	if record.UUID != "" {
		if _, seen := t.recordsSeen[record.UUID]; seen {
			t.mu.Unlock()
			return true
		}
		t.recordsSeen[record.UUID] = struct{}{}
	}
	if identity := messageIdentity(record, message, raw); identity != "" {
		if _, seen := t.usageSeen[identity]; !seen && len(message.Usage) > 0 {
			var used usage
			if err := json.Unmarshal(message.Usage, &used); err != nil {
				t.drift.Undecoded("an assistant usage", err)
			} else {
				t.usageSeen[identity] = struct{}{}
				if tokens := used.tokens(); tokens != (harness.Tokens{}) {
					t.tokens = t.tokens.Add(tokens)
					events = append(events, harness.Event{Kind: harness.EventUsage, Tokens: t.tokens.Total()})
				}
			}
		}
	}
	start := transcriptTime(record.Timestamp)
	for i, block := range blocks {
		key := blockIdentity(record, message, block, i, raw)
		if _, seen := t.blocksSeen[key]; seen {
			continue
		}
		t.blocksSeen[key] = struct{}{}
		switch block.Type {
		case "text":
			if record.IsCompactSummary || record.IsVisibleInTranscriptOnly {
				continue
			}
			text := strings.TrimSpace(block.Text)
			if text == "" {
				continue
			}
			if _, final := t.final[text]; final {
				continue
			}
			t.said = append(t.said, text)
			events = append(events, harness.Event{Kind: harness.EventText, Text: text})
		case "tool_use":
			text := harness.Summarise(block.Input)
			at := start
			if at.IsZero() {
				at = time.Now()
			}
			if block.ID != "" {
				t.calls[block.ID] = call{tool: block.Name, text: text, at: at}
			}
			events = append(events, harness.Event{Kind: harness.EventToolUse, Tool: block.Name, Text: text})
		}
	}
	t.mu.Unlock()
	return t.emit(ctx, events)
}

func (t *Transcript) toolResults(ctx context.Context, raw []byte) bool {
	var record transcriptLine
	if err := json.Unmarshal(raw, &record); err != nil {
		t.undecoded("a user record", err)
		return true
	}
	if t.foreign(record) {
		t.note("a transcript record for another session was ignored")
		return true
	}
	var message transcriptMessage
	if len(record.Message) == 0 || json.Unmarshal(record.Message, &message) != nil {
		t.undecoded("a user message", errors.New("no message object"))
		return true
	}
	var blocks []transcriptBlock
	if err := json.Unmarshal(message.Content, &blocks); err != nil {
		// A user message whose content is the prompt itself is not a tool
		// result, and not a decoding failure.
		return true
	}

	end := transcriptTime(record.Timestamp)
	var events []harness.Event
	t.mu.Lock()
	if record.UUID != "" {
		if _, seen := t.recordsSeen[record.UUID]; seen {
			t.mu.Unlock()
			return true
		}
		t.recordsSeen[record.UUID] = struct{}{}
	}
	for _, block := range blocks {
		if block.Type != "tool_result" || block.ToolUseID == "" {
			continue
		}
		pending, ok := t.calls[block.ToolUseID]
		if !ok {
			continue
		}
		delete(t.calls, block.ToolUseID)
		events = append(events, harness.Event{
			Kind: harness.EventToolDone, Tool: pending.tool, Text: pending.text,
			Took: toolTook(pending.at, end),
		})
	}
	t.mu.Unlock()
	return t.emit(ctx, events)
}

// emit sends observations, giving up when the reader is stopped. It never
// holds the state lock while a backpressured channel could block.
func (t *Transcript) emit(ctx context.Context, events []harness.Event) bool {
	for _, event := range events {
		select {
		case t.events <- event:
		case <-ctx.Done():
			return false
		case <-t.closed:
			return false
		}
	}
	return true
}

func (t *Transcript) undecoded(what string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.drift.Undecoded(what, err)
}

// foreign reports a record naming a session other than the one this reader was
// given. A transcript file should hold only its own session; ignoring the rest
// keeps parallel work from crossing into this outcome.
func (t *Transcript) foreign(record transcriptLine) bool {
	if t.opts.SessionID == "" {
		return false
	}
	id := record.SessionID
	if id == "" {
		id = record.SessionSnake
	}
	return id != "" && id != t.opts.SessionID
}

func (t *Transcript) note(what string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.drift.Missing(what)
}

// messageIdentity names the API response a record belongs to, so its usage is
// added once even though several records carry it.
func messageIdentity(record transcriptLine, message transcriptMessage, raw []byte) string {
	for _, id := range []string{message.ID, record.RequestID, record.UUID} {
		if id != "" {
			return id
		}
	}
	return rawIdentity(raw)
}

// blockIdentity names one content block. A tool block is named by its own id;
// anything else by the response and block index, so a replayed or preserved
// record is skipped while a new block of the same response is still emitted.
func blockIdentity(record transcriptLine, message transcriptMessage, block transcriptBlock, index int, raw []byte) string {
	if block.Type == "tool_use" && block.ID != "" {
		return "tool:" + block.ID
	}
	base := messageIdentity(record, message, raw)
	if record.APIBlockIndex != nil {
		return base + ":" + strconv.Itoa(*record.APIBlockIndex) + ":" + block.Type
	}
	return base + ":" + strconv.Itoa(index) + ":" + block.Type
}

func rawIdentity(raw []byte) string {
	sum := sha256.Sum256(bytes.TrimSpace(raw))
	return fmt.Sprintf("%x", sum)
}

func transcriptTime(text string) time.Time {
	if text == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return at
}

func toolTook(start, end time.Time) time.Duration {
	switch {
	case start.IsZero():
		return 0
	case !end.IsZero() && end.After(start):
		return end.Sub(start)
	case end.IsZero():
		return time.Since(start)
	default:
		return 0
	}
}
