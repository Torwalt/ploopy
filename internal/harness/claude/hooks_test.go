package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newCollector(t *testing.T, sessionID, logPath string) *HookCollector {
	t.Helper()
	collector, err := NewHookCollector(HookOptions{SessionID: sessionID, LogPath: logPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { collector.Close() })
	return collector
}

func forward(t *testing.T, collector *HookCollector, token, event string) {
	t.Helper()
	if err := ForwardHook(collector.Socket(), token, strings.NewReader(event)); err != nil {
		t.Fatalf("forwarding %s: %v", event, err)
	}
}

// reply writes a raw request to the collector's socket and returns its answer.
func reply(t *testing.T, socket, request string) string {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte(request + "\n")); err != nil {
		t.Fatal(err)
	}
	answer, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(answer)
}

func next(t *testing.T, collector *HookCollector) Hook {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hook, ok := collector.Next(ctx)
	if !ok {
		t.Fatal("the collector had no event to give")
	}
	return hook
}

type hookSettingsDocument struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func decodeSettings(t *testing.T, text string) hookSettingsDocument {
	t.Helper()
	var settings hookSettingsDocument
	if err := json.Unmarshal([]byte(text), &settings); err != nil {
		t.Fatalf("settings %q: %v", text, err)
	}
	return settings
}

// The guard remains, the lifecycle events are added beside it, and the
// document stays an additive --settings payload rather than a replacement.
func TestHookSettingsKeepTheGuardAndAddLifecycle(t *testing.T) {
	collector := newCollector(t, "session-1", "")

	settings := decodeSettings(t, hookSettings(collector))
	guard := settings.Hooks["PreToolUse"]
	if len(guard) != 1 || guard[0].Matcher != "Bash" || len(guard[0].Hooks) != 1 ||
		guard[0].Hooks[0].Type != "command" || !strings.HasSuffix(guard[0].Hooks[0].Command, "'guard'") {
		t.Fatalf("guard settings %+v", guard)
	}
	for _, event := range lifecycleHooks {
		groups := settings.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("%s settings %+v", event, groups)
		}
		forward := groups[0].Hooks[0]
		if forward.Type != "command" || !strings.HasSuffix(forward.Command, "'hook'") {
			t.Fatalf("%s forward %+v", event, forward)
		}
	}

	// Print mode keeps its old shape: the guard and no lifecycle collector.
	printSettings := decodeSettings(t, hookSettings(nil))
	if len(printSettings.Hooks) != 1 || len(printSettings.Hooks["PreToolUse"]) != 1 {
		t.Fatalf("print settings %+v", printSettings.Hooks)
	}

	env := collector.Env()
	if len(env) != 2 || !strings.HasPrefix(env[0], HookEndpointEnv+"=") || !strings.HasPrefix(env[1], HookTokenEnv+"=") {
		t.Fatalf("environment %v", env)
	}
	dir := filepath.Dir(collector.Socket())
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("ipc directory %q: %v %v", dir, info, err)
	}
	if info, err := os.Stat(collector.Socket()); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("endpoint %q: %v %v", collector.Socket(), info, err)
	}
}

func TestConcurrentCollectorsOnlyAcceptTheirOwnSession(t *testing.T) {
	first := newCollector(t, "first", "")
	second := newCollector(t, "second", "")
	if first.Socket() == second.Socket() || first.token == second.token {
		t.Fatal("two collectors shared private state")
	}

	forward(t, first, first.token, `{"hook_event_name":"SessionStart","session_id":"first","source":"startup"}`)
	forward(t, second, second.token, `{"hook_event_name":"SessionStart","session_id":"second","source":"startup"}`)

	if err := ForwardHook(first.Socket(), first.token,
		strings.NewReader(`{"hook_event_name":"Stop","session_id":"second"}`)); err == nil {
		t.Fatal("a foreign session's event was accepted")
	}
	if err := ForwardHook(second.Socket(), first.token,
		strings.NewReader(`{"hook_event_name":"Stop","session_id":"second"}`)); err == nil {
		t.Fatal("another session's token reached the endpoint")
	}

	if hooks := first.Accepted(); len(hooks) != 1 || hooks[0].SessionID != "first" {
		t.Fatalf("first accepted %+v", hooks)
	}
	if hooks := second.Accepted(); len(hooks) != 1 || hooks[0].SessionID != "second" {
		t.Fatalf("second accepted %+v", hooks)
	}
	if notes := strings.Join(first.Notes(), "\n"); !strings.Contains(notes, "another session") {
		t.Fatalf("first notes %q", notes)
	}
	if notes := strings.Join(second.Notes(), "\n"); !strings.Contains(notes, "token") {
		t.Fatalf("second notes %q", notes)
	}
}

func TestMalformedHooksAreRefusedAndDuplicatesAreNotCountedTwice(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "hooks.jsonl")
	collector := newCollector(t, "session-1", logPath)

	if err := ForwardHook(collector.Socket(), collector.token, strings.NewReader("not json")); err == nil {
		t.Fatal("a non-JSON event was forwarded")
	}
	// Bypass the forwarder to exercise the receiver with a structurally
	// invalid request, an invalid hook and a hook that names no event.
	if answer := reply(t, collector.Socket(), "not json"); answer != "rejected" {
		t.Fatalf("malformed request reply %q", answer)
	}
	if answer := reply(t, collector.Socket(), `{"token":"`+collector.token+`","hook":"text"}`); answer != "rejected" {
		t.Fatalf("malformed reply %q", answer)
	}
	if answer := reply(t, collector.Socket(), `{"token":"`+collector.token+`","hook":{}}`); answer != "rejected" {
		t.Fatalf("empty hook reply %q", answer)
	}

	stop := `{"hook_event_name":"Stop","session_id":"session-1","last_assistant_message":"done"}`
	forward(t, collector, collector.token, stop)
	forward(t, collector, collector.token, stop)
	forward(t, collector, collector.token,
		`{"hook_event_name":"Stop","session_id":"session-1","prompt_id":"next","last_assistant_message":"done"}`)

	if hooks := collector.Accepted(); len(hooks) != 2 {
		t.Fatalf("accepted %+v", hooks)
	}
	// The log is durable once the temporary endpoint is gone.
	if err := collector.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var records int
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record struct {
			At   time.Time       `json:"at"`
			Hook json.RawMessage `json:"hook"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.At.IsZero() || record.Hook == nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		records++
	}
	if records != 2 {
		t.Fatalf("%d log records, want 2", records)
	}
	if notes := strings.Join(collector.Notes(), "\n"); !strings.Contains(notes, "malformed") || !strings.Contains(notes, "decode") {
		t.Fatalf("notes %q", notes)
	}
}

func TestAClosedEndpointRefusesForwardingAndReleasesReaders(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	socket, token := collector.Socket(), collector.token

	// A child can die while a hook connection is still open. Closing the
	// collector must release that reader instead of waiting for it.
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	closed := make(chan error, 1)
	go func() { closed <- collector.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for an idle hook reader")
	}

	if err := ForwardHook(socket, token, strings.NewReader(`{"hook_event_name":"Stop","session_id":"session-1"}`)); err == nil {
		t.Fatal("a closed endpoint accepted a hook")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, ok := collector.Next(ctx); ok {
		t.Fatal("a closed collector still offered an event")
	}
	if err := collector.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(socket)); !os.IsNotExist(err) {
		t.Fatalf("ipc directory survived Close: %v", err)
	}
}

// Stop can arrive before Claude has flushed the final message to the
// transcript. Retaining the hook's own field is what keeps that message.
func TestStopRetainsItsMessageAndBackgroundWork(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	transcript := filepath.Join(t.TempDir(), "not-written-yet.jsonl")

	forward(t, collector, collector.token, `{"hook_event_name":"SessionStart","session_id":"session-1",`+
		`"source":"startup","transcript_path":"`+transcript+`","cwd":"/work"}`)
	forward(t, collector, collector.token, `{"hook_event_name":"UserPromptSubmit","session_id":"session-1",`+
		`"prompt":"do the unit"}`)
	forward(t, collector, collector.token, `{"hook_event_name":"Stop","session_id":"session-1",`+
		`"stop_hook_active":false,"last_assistant_message":"The unit is done.\n\nDONE",`+
		`"background_tasks":[{"id":"task-1","type":"local_agent","status":"running","description":"a subagent"}],`+
		`"session_crons":[{"id":"cron-1","schedule":"0 9 * * *","recurring":true,"prompt":"check"}]}`)

	start := next(t, collector)
	if start.Event != "SessionStart" || start.Source != "startup" || start.TranscriptPath != transcript || start.Cwd != "/work" {
		t.Fatalf("session start %+v", start)
	}
	prompt := next(t, collector)
	if prompt.Event != "UserPromptSubmit" || prompt.Prompt != "do the unit" {
		t.Fatalf("prompt %+v", prompt)
	}
	stop := next(t, collector)
	if stop.Event != "Stop" || stop.LastAssistant != "The unit is done.\n\nDONE" {
		t.Fatalf("stop %+v", stop)
	}
	if len(stop.BackgroundTasks) != 1 || stop.BackgroundTasks[0].Status != "running" || stop.BackgroundTasks[0].Type != "local_agent" {
		t.Fatalf("background tasks %+v", stop.BackgroundTasks)
	}
	if len(stop.SessionCrons) != 1 || stop.SessionCrons[0].Schedule != "0 9 * * *" || !stop.SessionCrons[0].Recurring {
		t.Fatalf("session crons %+v", stop.SessionCrons)
	}
}

func fakeVersion(t *testing.T, output string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' " + shellQuote(output) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAnOlderClaudeIsDiagnosedBeforeHooksAreUsed(t *testing.T) {
	fakeVersion(t, "2.0.0 (Claude Code)")
	err := CheckHookSupport(context.Background())
	if err == nil || !strings.Contains(err.Error(), "too old") || !strings.Contains(err.Error(), MinClaudeVersion) {
		t.Fatalf("old version diagnostic %v", err)
	}

	fakeVersion(t, TestedClaudeVersion+" (Claude Code)")
	if err := CheckHookSupport(context.Background()); err != nil {
		t.Fatalf("the tested version was refused: %v", err)
	}

	fakeVersion(t, "not a version")
	err = CheckHookSupport(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not understood") || !strings.Contains(err.Error(), MinClaudeVersion) {
		t.Fatalf("unknown version diagnostic %v", err)
	}
}

func TestStopFailureAndSessionEndAreKeptDistinct(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	forward(t, collector, collector.token, `{"hook_event_name":"StopFailure","session_id":"session-1",`+
		`"error":"rate_limit","last_assistant_message":"I was cut off."}`)
	forward(t, collector, collector.token, `{"hook_event_name":"SessionEnd","session_id":"session-1","reason":"prompt_input_exit"}`)

	failure := next(t, collector)
	if failure.Event != "StopFailure" || failure.Error != "rate_limit" || failure.LastAssistant != "I was cut off." {
		t.Fatalf("stop failure %+v", failure)
	}
	end := next(t, collector)
	if end.Event != "SessionEnd" || end.Reason != "prompt_input_exit" {
		t.Fatalf("session end %+v", end)
	}
}

func TestAnUnknownLifecycleEventIsRefused(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	err := ForwardHook(collector.Socket(), collector.token,
		strings.NewReader(`{"hook_event_name":"SubagentStop","session_id":"session-1"}`))
	if err == nil {
		t.Fatal("an uncollected event was accepted")
	}
	if len(collector.Accepted()) != 0 {
		t.Fatalf("accepted %+v", collector.Accepted())
	}
	if notes := strings.Join(collector.Notes(), "\n"); !strings.Contains(notes, "unsupported hook event") {
		t.Fatalf("notes %q", notes)
	}
}

func TestVersionComparison(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want int
	}{
		{"2.1.287", "2.1.287", 0},
		{"2.1.286", "2.1.287", -1},
		{"2.2.0", "2.1.287", 1},
		{"3.0.0", "2.9.9", 1},
	} {
		if got := compareVersion(strings.Split(test.a, "."), strings.Split(test.b, ".")); got != test.want {
			t.Fatalf("compare %s %s = %d, want %d", test.a, test.b, got, test.want)
		}
	}
}

func TestShellCommandQuotesEveryArgument(t *testing.T) {
	if got, want := shellCommand("/a b/ploopy's", "hook"), `'/a b/ploopy'\''s' 'hook'`; got != want {
		t.Fatalf("shell command %q, want %q", got, want)
	}
}

func TestForwardHookWithoutACollector(t *testing.T) {
	if err := ForwardHook("", "", strings.NewReader(`{}`)); err == nil {
		t.Fatal("forwarding without a collector succeeded")
	}
	if err := ForwardHook(filepath.Join(t.TempDir(), "missing.sock"), "token", strings.NewReader(`{}`)); err == nil {
		t.Fatal("forwarding to a missing endpoint succeeded")
	}
}

func TestHookEventsDisplayTheirEventName(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	for _, event := range lifecycleHooks {
		forward(t, collector, collector.token, fmt.Sprintf(`{"hook_event_name":%q,"session_id":"session-1"}`, event))
	}
	for i, event := range lifecycleHooks {
		if got := next(t, collector); got.Event != event {
			t.Fatalf("event %d = %q, want %q", i, got.Event, event)
		}
	}
}
