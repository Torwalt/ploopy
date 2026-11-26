package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
)

// fakeClaude puts a script named `claude` on PATH that records its arguments
// and prints the stream-json lines the test wants.
func fakeClaude(t *testing.T, lines string) string {
	t.Helper()
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + args + "\ncat <<'STREAM'\n" + lines + "\nSTREAM\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

func start(t *testing.T, spec harness.Spec) (harness.Outcome, []harness.Event) {
	t.Helper()
	if spec.Timeout == 0 {
		spec.Timeout = 30 * time.Second
	}
	if spec.Dir == "" {
		spec.Dir = t.TempDir()
	}
	session, err := New().Start(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	var events []harness.Event
	for event := range session.Events() {
		events = append(events, event)
	}
	outcome, err := session.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return outcome, events
}

const successStream = `{"type":"system","subtype":"init","session_id":"abc"}
{"type":"system","subtype":"tokens","estimated_tokens":1200,"session_id":"abc"}
{"type":"assistant","session_id":"abc","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}}]}}
{"type":"assistant","session_id":"abc","message":{"content":[{"type":"text","text":"Implemented the unit.\n\nDONE"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Implemented the unit.\n\nDONE","num_turns":4,"duration_ms":1490,"total_cost_usd":1.25,"usage":{"input_tokens":10,"cache_creation_input_tokens":22015,"cache_read_input_tokens":300,"output_tokens":45,"output_tokens_details":{"thinking_tokens":37}},"session_id":"abc"}`

// The outcome comes from the structured result, not from scraping a tail.
func TestTheOutcomeComesFromTheResultEvent(t *testing.T) {
	fakeClaude(t, successStream)

	outcome, _ := start(t, harness.Spec{Prompt: "do the unit", SessionID: "abc"})
	if outcome.Marker != harness.Done {
		t.Fatalf("marker %q", outcome.Marker)
	}
	if outcome.CostUSD != 1.25 || outcome.Turns != 4 {
		t.Fatalf("cost %v turns %d", outcome.CostUSD, outcome.Turns)
	}
	// Thinking is part of the output count and is not counted twice.
	want := harness.Tokens{Input: 10, Output: 8, Reasoning: 37, CacheRead: 300, CacheWrite: 22015}
	if outcome.Tokens != want {
		t.Fatalf("tokens %+v, want %+v", outcome.Tokens, want)
	}
	if outcome.SessionID != "abc" {
		t.Fatalf("session id %q", outcome.SessionID)
	}
	if outcome.Transport != harness.TransportPrint {
		t.Fatalf("transport %q, want print", outcome.Transport)
	}
	if outcome.Exit != 0 || outcome.TimedOut {
		t.Fatalf("exit %d timedOut %v", outcome.Exit, outcome.TimedOut)
	}
	if outcome.RateLimit != nil {
		t.Fatalf("a successful session reported a limit: %+v", outcome.RateLimit)
	}
}

func TestToolUsesAndTextBecomeEvents(t *testing.T) {
	fakeClaude(t, successStream)

	_, events := start(t, harness.Spec{Prompt: "do the unit", SessionID: "abc"})
	var tools, texts int
	var tokens, cost float64
	for _, event := range events {
		switch event.Kind {
		case harness.EventToolUse:
			tools++
			if event.Tool != "Bash" || !strings.Contains(event.Text, "go test") {
				t.Fatalf("tool event %+v", event)
			}
		case harness.EventText:
			texts++
		case harness.EventUsage:
			tokens = max(tokens, float64(event.Tokens))
			cost = max(cost, event.CostUSD)
		}
	}
	if tools != 1 || texts != 1 {
		t.Fatalf("tools %d texts %d", tools, texts)
	}
	if tokens != 1200 || cost != 1.25 {
		t.Fatalf("the run was not costed: tokens %v cost %v", tokens, cost)
	}
}

func TestTheSessionIsStartedTheWayAnUnattendedRunNeeds(t *testing.T) {
	argsFile := fakeClaude(t, successStream)
	start(t, harness.Spec{
		Prompt: "do the unit", Model: "sonnet", Effort: "high",
		SessionID: "abc", Title: "ploopy PASS 1.1",
		MaxBudgetUSD: 5,
		Deny:         []string{"WebFetch"},
	})

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	joined := strings.Join(args, " ")

	// stream-json refuses to run with --print unless --verbose is given.
	for _, want := range []string{
		"-p", "--input-format stream-json", "--output-format stream-json", "--verbose",
		"--permission-mode bypassPermissions",
		"--model sonnet", "--effort high", "--session-id abc",
		"--max-budget-usd 5",
		"--disallowedTools WebFetch",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the session was started without %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(joined, "--settings") || !strings.Contains(joined, "PreToolUse") {
		t.Fatalf("the guard hook was not installed:\n%s", joined)
	}
}

func TestAUsageLimitIsNotABlock(t *testing.T) {
	fakeClaude(t, `{"type":"result","subtype":"error_rate_limit","is_error":true,`+
		`"result":"You have reached your usage limit. It resets at 4pm.","session_id":"abc"}`)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.Marker == harness.Blocked {
		t.Fatal("a usage limit must never be read as a block")
	}
	if outcome.RateLimit == nil {
		t.Fatal("the usage limit was not recognised")
	}
	if outcome.RateLimit.ResetAt.IsZero() {
		t.Fatal("the reset time was not read")
	}
}

func TestTheSpendingCapIsADeliberateStop(t *testing.T) {
	fakeClaude(t, `{"type":"result","subtype":"error_budget_exceeded","is_error":true,`+
		`"result":"The session exceeded its budget.","session_id":"abc"}`)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.Exhausted == "" {
		t.Fatal("a spending cap should stop the run deliberately")
	}
	if outcome.RateLimit != nil {
		t.Fatal("a spending cap is not something to wait out")
	}
}

func TestOutputThatIsNotJsonDoesNotCrashTheAdapter(t *testing.T) {
	fakeClaude(t, "not json at all\n"+successStream)

	outcome, events := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.Marker != harness.Done {
		t.Fatalf("marker %q", outcome.Marker)
	}
	var raw int
	for _, event := range events {
		if event.Kind == harness.EventRaw {
			raw++
		}
	}
	if raw != 1 {
		t.Fatalf("%d raw events, want 1", raw)
	}
	// What a harness prints beside its stream, such as a warning, is not drift.
	if len(outcome.Degraded) != 0 {
		t.Fatalf("degraded %v", outcome.Degraded)
	}
}

func TestASessionThatNeverReportsAResultFallsBackToItsText(t *testing.T) {
	fakeClaude(t, `{"type":"assistant","session_id":"abc","message":{"content":[{"type":"text","text":"I cannot go on.\n\nBLOCKED the premise is wrong"}]}}`)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.Marker != harness.Blocked || outcome.Reason != "the premise is wrong" {
		t.Fatalf("outcome %+v", outcome)
	}
	if outcome.SessionID != "abc" {
		t.Fatalf("session id %q", outcome.SessionID)
	}
	if len(outcome.Degraded) != 1 || !strings.Contains(outcome.Degraded[0], "no result event") {
		t.Fatalf("degraded %v", outcome.Degraded)
	}
}

func TestTheGuardReadsAToolCall(t *testing.T) {
	denied, reason := Guard([]byte(`{"tool_name":"Bash","tool_input":{"command":"git -C . push"}}`))
	if !denied || reason == "" {
		t.Fatalf("denied=%v reason=%q", denied, reason)
	}
	if denied, _ := Guard([]byte(`{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`)); denied {
		t.Fatal("ordinary work was refused")
	}
	if denied, _ := Guard([]byte(`{"tool_name":"Read","tool_input":{}}`)); denied {
		t.Fatal("a tool call with no command was refused")
	}
}

// Claude Code reports no times, so a call runs from when it was seen until its
// result is.
func TestAToolCallIsTimedUntilItsResult(t *testing.T) {
	fakeClaude(t, `{"type":"assistant","session_id":"abc","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"just test"}}]}}
{"type":"user","session_id":"abc","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}
{"type":"user","session_id":"abc","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_unknown","content":"ok"}]}}`)

	_, events := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	var done []harness.Event
	for _, event := range events {
		if event.Kind == harness.EventToolDone {
			done = append(done, event)
		}
	}
	if len(done) != 1 || done[0].Tool != "Bash" || done[0].Text != "just test" || done[0].Took < 0 {
		t.Fatalf("finished calls %+v", done)
	}
}

func windowEvent(status string, session, weekly float64) string {
	return fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":%q,"resetsAt":1792066200,`+
		`"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":%g,"resetsAt":1792066200},`+
		`"seven_day":{"utilization":%g,"resetsAt":1792504800}}},"session_id":"abc"}`, status, session, weekly)
}

// subscriptionStream is a session logged in to a subscription, which reports
// usage windows, without any of them.
var subscriptionStream = strings.Replace(successStream, `"subtype":"init"`, `"subtype":"init","apiKeySource":"none"`, 1)

func TestTheUsageWindowsComeFromRateLimitEvents(t *testing.T) {
	fakeClaude(t, windowEvent("allowed", 0.59, 0.4)+"\n"+windowEvent("allowed_warning", 0.72, 0.41)+"\n"+
		subscriptionStream)

	outcome, events := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	before, after := outcome.BudgetBefore, outcome.Budget
	if before == nil || after == nil || before.Session.Used != 0.59 || after.Session.Used != 0.72 || after.Weekly.Used != 0.41 {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if !after.Session.ResetAt.Equal(time.Unix(1792066200, 0)) || after.Session.Length != harness.SessionWindow ||
		!after.Weekly.ResetAt.Equal(time.Unix(1792504800, 0)) {
		t.Fatalf("windows %+v", after)
	}
	budgets := 0
	for _, event := range events {
		if event.Kind == harness.EventBudget {
			budgets++
		}
	}
	if budgets != 2 {
		t.Fatalf("%d budget events, want 2", budgets)
	}
	if len(outcome.Degraded) != 0 {
		t.Fatalf("degraded %v", outcome.Degraded)
	}
}

func TestARejectedWindowSaysWhenItResets(t *testing.T) {
	fakeClaude(t, windowEvent("rejected", 1, 0.43)+"\n"+
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,`+
		`"result":"You've hit your session limit","session_id":"abc"}`)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.RateLimit == nil {
		t.Fatal("the usage limit was not recognised")
	}
	if want := time.Unix(1792066200, 0).Add(2 * time.Minute); !outcome.RateLimit.ResetAt.Equal(want) {
		t.Fatalf("reset %v, want %v", outcome.RateLimit.ResetAt, want)
	}
}

// The event's reset is exact; the prose is rounded and names no day, so a
// weekly limit read from it would lift tomorrow.
func TestTheRejectedEventsResetOverridesTheProse(t *testing.T) {
	fakeClaude(t, windowEvent("rejected", 0.4, 1)+"\n"+
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,`+
		`"result":"You've hit your weekly limit · resets 4pm (Europe/Berlin)","session_id":"abc"}`)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if want := time.Unix(1792066200, 0).Add(2 * time.Minute); outcome.RateLimit == nil || !outcome.RateLimit.ResetAt.Equal(want) {
		t.Fatalf("limit %+v, want a reset at %v", outcome.RateLimit, want)
	}
}

// A field Claude Code changed the type of loses the numbers, never the run.
func TestAResultThatNoLongerDecodesIsReportedAsDegraded(t *testing.T) {
	fakeClaude(t, strings.Replace(successStream, `"num_turns":4`, `"num_turns":"4"`, 1))

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if outcome.Marker != harness.Done {
		t.Fatalf("marker %q", outcome.Marker)
	}
	joined := strings.Join(outcome.Degraded, "\n")
	if !strings.Contains(joined, "did not decode: result") || !strings.Contains(joined, "no result event") {
		t.Fatalf("degraded %v", outcome.Degraded)
	}
}

func TestASubscriptionSessionWithoutWindowsIsDegraded(t *testing.T) {
	fakeClaude(t, subscriptionStream)

	outcome, _ := start(t, harness.Spec{Prompt: "x", SessionID: "abc"})
	if len(outcome.Degraded) != 1 || !strings.Contains(outcome.Degraded[0], "rate_limit_event") {
		t.Fatalf("degraded %v", outcome.Degraded)
	}
}

// streamingClaude puts a `claude` script on PATH that records its first stdin
// line, then runs body.
func streamingClaude(t *testing.T, body string) (stdinFile string) {
	t.Helper()
	dir := t.TempDir()
	stdinFile = filepath.Join(dir, "stdin")
	script := "#!/bin/sh\nIFS= read -r first\nprintf '%s\\n' \"$first\" > " + stdinFile + "\n" + body
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return stdinFile
}

// waitWithin fails the test if the session's Wait does not return.
func waitWithin(t *testing.T, session harness.Session) harness.Outcome {
	t.Helper()
	got := make(chan harness.Outcome, 1)
	go func() {
		for range session.Events() {
		}
		outcome, _ := session.Wait()
		got <- outcome
	}()
	select {
	case outcome := <-got:
		return outcome
	case <-time.After(10 * time.Second):
		t.Fatal("Wait did not return")
		return harness.Outcome{}
	}
}

func startSession(t *testing.T, prompt string) harness.Session {
	t.Helper()
	session, err := New().Start(context.Background(), harness.Spec{
		Prompt: prompt, Dir: t.TempDir(), Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// The prompt is the first stdin line, as the user message stream-json reads.
func TestThePromptIsTheFirstStdinLineAsAUserMessage(t *testing.T) {
	stdinFile := streamingClaude(t, "")
	prompt := "do the \"unit\"\nsecond line"
	waitWithin(t, startSession(t, prompt))

	raw, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"user","message":{"role":"user","content":"do the \"unit\"\nsecond line"}}`
	if got := strings.TrimSuffix(string(raw), "\n"); got != want {
		t.Fatalf("first stdin line\n got %s\nwant %s", got, want)
	}
}

// A session ends once stdin is closed after its result.
func TestASessionThatWaitsForStdinToCloseEndsAfterItsResult(t *testing.T) {
	streamingClaude(t, "printf '%s\\n' '"+strings.ReplaceAll(successStream[strings.LastIndex(successStream, "\n")+1:], "'", "")+"'\ncat > /dev/null\n")
	outcome := waitWithin(t, startSession(t, "x"))
	if outcome.Marker != harness.Done || outcome.Exit != 0 {
		t.Fatalf("marker %q exit %d", outcome.Marker, outcome.Exit)
	}
}

func TestASessionThatExitsWithoutAResultEnds(t *testing.T) {
	streamingClaude(t, "exit 3\n")
	outcome := waitWithin(t, startSession(t, "x"))
	if outcome.Exit != 3 {
		t.Fatalf("exit %d", outcome.Exit)
	}
}

func TestAKilledSessionEnds(t *testing.T) {
	streamingClaude(t, "cat > /dev/null\n")
	session := startSession(t, "x")
	time.AfterFunc(200*time.Millisecond, session.Kill)
	outcome := waitWithin(t, session)
	if outcome.Exit == 0 {
		t.Fatalf("a killed session exited %d", outcome.Exit)
	}
}
