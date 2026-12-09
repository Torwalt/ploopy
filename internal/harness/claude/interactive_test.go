package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/Torwalt/ploopy/internal/harness"
)

const (
	fakeScenarioEnv = "PLOOPY_TEST_CLAUDE_SCENARIO"
	fakeDirEnv      = "PLOOPY_TEST_CLAUDE_DIR"
	fakeSessionEnv  = "PLOOPY_TEST_CLAUDE_SESSION"
	fakePathEnv     = "PLOOPY_TEST_CLAUDE_TRANSCRIPT"
	fakeSessionID   = "3d9f0d3e-6f39-4d20-8b5c-4a86b6d3a8f1"

	fakeSessionReset = int64(1893456000)
	fakeWeeklyReset  = int64(1894060800)
)

func pointer[T any](value T) *T { return &value }

// fakeStatus forwards one native statusline observation the way the installed
// status line command would.
func fakeStatus(cost *float64, session, weekly *float64, resets bool) error {
	event := map[string]any{"session_id": fakeSessionID}
	if cost != nil {
		event["cost"] = map[string]any{"total_cost_usd": *cost}
	}
	if session != nil || weekly != nil {
		limits := map[string]any{}
		if session != nil {
			window := map[string]any{"used_percentage": *session}
			if resets {
				window["resets_at"] = fakeSessionReset
			}
			limits["five_hour"] = window
		}
		if weekly != nil {
			window := map[string]any{"used_percentage": *weekly}
			if resets {
				window["resets_at"] = fakeWeeklyReset
			}
			limits["seven_day"] = window
		}
		event["rate_limits"] = limits
	}
	return fakeForwardStatus(event)
}

func fakeForwardStatus(event map[string]any) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return ForwardStatus(os.Getenv(HookEndpointEnv), os.Getenv(HookTokenEnv), raw)
}

// fakeComposedStatusline runs the statusLine command the adapter installed in
// --settings, exactly as Claude Code would, with an observation on stdin.
func fakeComposedStatusline(args []string, event map[string]any) (string, error) {
	settings := settingsArgument(args)
	var document struct {
		StatusLine struct {
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	if err := json.Unmarshal([]byte(settings), &document); err != nil {
		return "", err
	}
	if strings.TrimSpace(document.StatusLine.Command) == "" {
		return "", fmt.Errorf("interactive settings carry no status line command")
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	cmd := exec.Command("sh", "-c", document.StatusLine.Command)
	cmd.Stdin = bytes.NewReader(raw)
	output, err := cmd.Output()
	return strings.TrimSpace(string(output)), err
}

func settingsArgument(args []string) string {
	for i, arg := range args {
		if arg == "--settings" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(arg, "--settings=") {
			return strings.TrimPrefix(arg, "--settings=")
		}
	}
	return ""
}

func TestMain(m *testing.M) {
	// The adapter installs this test binary as the status line command, so the
	// same entry point serves the fake Claude and the composed wrapper.
	if len(os.Args) > 1 && os.Args[1] == "statusline" {
		_ = RunStatusline(context.Background(), os.Stdin, os.Stdout)
		os.Exit(0)
	}
	if scenario := os.Getenv(fakeScenarioEnv); scenario != "" {
		os.Exit(fakeClaudeMain(scenario, os.Getenv(fakeDirEnv)))
	}
	os.Exit(m.Run())
}

func requireInteractive(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("interactive PTY tests need linux or darwin")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("interactive PTY tests need sh")
	}
	if _, err := os.Executable(); err != nil {
		t.Skip("interactive PTY tests need the test binary")
	}
}

// fakeInteractiveClaude puts a script named claude on PATH that runs this test
// binary in fake-session mode. The scenario and paths travel in the environment
// the adapter hands to the child.
func fakeInteractiveClaude(t *testing.T, scenario string) (dir, transcript string) {
	t.Helper()
	requireInteractive(t)
	dir = t.TempDir()
	transcript = filepath.Join(dir, "transcript.jsonl")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec " + shellQuote(self) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeScenarioEnv, scenario)
	t.Setenv(fakeDirEnv, dir)
	t.Setenv(fakeSessionEnv, fakeSessionID)
	t.Setenv(fakePathEnv, transcript)
	// Keep the author's real settings and policy out of the test.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH", filepath.Join(dir, "no-managed-settings.json"))
	return dir, transcript
}

func interactiveHarness() *Harness {
	h := New()
	h.Interactive = true
	return h
}

func interactiveSpec(dir string) harness.Spec {
	return harness.Spec{
		Prompt: "do the unit", Model: "sonnet", Effort: "high",
		SessionID: fakeSessionID, Title: "ploopy PASS 1.1",
		Dir: dir, Timeout: 30 * time.Second,
	}
}

func runInteractive(t *testing.T, spec harness.Spec) (harness.Outcome, []harness.Event, error) {
	t.Helper()
	session, err := interactiveHarness().Start(context.Background(), spec)
	if err != nil {
		return harness.Outcome{}, nil, err
	}
	var events []harness.Event
	for event := range session.Events() {
		events = append(events, event)
	}
	outcome, err := session.Wait()
	return outcome, events, err
}

func waitForFileWithin(t *testing.T, path string, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

func TestInteractiveSessionUsesARealTerminalAndNoPrintArguments(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "success")
	spec := interactiveSpec(dir)
	spec.Prompt = "do the \"unit\"\nsecond line"
	spec.Deny = []string{"WebFetch"}
	spec.LogPath = filepath.Join(dir, "session.log")

	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done || outcome.Exit != 0 || outcome.TimedOut {
		t.Fatalf("outcome %+v", outcome)
	}
	if outcome.SessionID != fakeSessionID {
		t.Fatalf("session id %q", outcome.SessionID)
	}
	if outcome.Transport != harness.TransportInteractive {
		t.Fatalf("transport %q, want interactive", outcome.Transport)
	}
	if outcome.Tokens.Total() == 0 {
		t.Fatal("the transcript reported no tokens")
	}
	rawLog, err := os.ReadFile(spec.LogPath)
	if err != nil || !strings.Contains(string(rawLog), "? for shortcuts") {
		t.Fatalf("raw PTY log %q: %v", rawLog, err)
	}
	hooksLog, err := os.ReadFile(filepath.Join(dir, "session.hooks.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(hooksLog)), "\n") {
		var record struct {
			At   time.Time       `json:"at"`
			Hook json.RawMessage `json:"hook"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.At.IsZero() || record.Hook == nil {
			t.Fatalf("hook log line %q: %v", line, err)
		}
	}

	if raw, err := os.ReadFile(filepath.Join(dir, "tty")); err != nil || strings.TrimSpace(string(raw)) != "yes" {
		t.Fatalf("the child's streams were not a terminal: %q %v", raw, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--permission-mode bypassPermissions", "--model sonnet", "--effort high",
		"--session-id " + fakeSessionID, "--name ploopy PASS 1.1",
		"--disallowedTools WebFetch", "--settings",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("interactive argv is missing %q:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"-p", "--print", "--input-format", "--output-format"} {
		for _, arg := range args {
			if arg == forbidden || strings.HasPrefix(arg, forbidden+"=") {
				t.Fatalf("interactive argv contains print option %q:\n%s", forbidden, joined)
			}
		}
	}
	// The positional prompt is data after --, never part of a shell command.
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != spec.Prompt {
		t.Fatalf("the prompt was not the final positional argument:\n%s", joined)
	}
}

func TestInteractiveLargePromptIsPastedExactly(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "paste")
	// Larger than the argument limit, multiline, Unicode and shell-shaped.
	prompt := strings.Repeat("line with \"quotes\" $(and) `ticks` — 日本語\n", 3000)
	spec := interactiveSpec(dir)
	spec.Prompt = prompt

	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("marker %q", outcome.Marker)
	}
	pasted, err := os.ReadFile(filepath.Join(dir, "paste"))
	if err != nil {
		t.Fatal(err)
	}
	if string(pasted) != prompt {
		t.Fatalf("pasted %d bytes, want %d", len(pasted), len(prompt))
	}
	raw, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), prompt) {
		t.Fatal("a large prompt was put in argv")
	}
}

func TestInteractiveTrustDialogIsNotAccepted(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "trust")
	start := time.Now()
	_, _, err := runInteractive(t, interactiveSpec(dir))
	if err == nil || !strings.Contains(err.Error(), "trust") {
		t.Fatalf("trust dialog error %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the trust dialog was not refused promptly")
	}
}

func TestInteractiveAuthFailureIsReported(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "auth")
	_, _, err := runInteractive(t, interactiveSpec(dir))
	if err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("auth error %v", err)
	}
}

func TestInteractiveUnknownDialogIsNotAnswered(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "unknown")
	_, _, err := runInteractive(t, interactiveSpec(dir))
	if err == nil || !strings.Contains(err.Error(), "will not answer") {
		t.Fatalf("unknown dialog error %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "transcript.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("the unknown dialog started a transcript: %v", err)
	}
}

// A prompt can reach the terminal before UserPromptSubmit does. Its own
// dialog-like prose must not be read as a startup prompt to refuse.
func TestInteractivePromptTextIsNotAStartupDialog(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "prompt-echo")
	spec := interactiveSpec(dir)
	spec.Prompt = "Run the unit.\n\nDo you want to continue? (y/n)\ntrust this folder"

	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestInteractivePastedPromptTextIsNotAStartupDialog(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "prompt-echo")
	spec := interactiveSpec(dir)
	prompt := strings.Repeat("context line\n", 6000) +
		"Do you want to continue? (y/n)\ntrust this folder\n"
	spec.Prompt = prompt

	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("outcome %+v", outcome)
	}
	pasted, err := os.ReadFile(filepath.Join(dir, "paste"))
	if err != nil {
		t.Fatal(err)
	}
	if string(pasted) != prompt {
		t.Fatalf("pasted %d bytes, want %d", len(pasted), len(prompt))
	}
}

func TestStartupDialogStillSeesADialogOutsideThePrompt(t *testing.T) {
	prompt := "Do you want to continue? (y/n)"
	if got := startupDialog("Do you want to continue? (y/n)\r\n", prompt); got != "" {
		t.Fatalf("the prompt's own text was treated as a dialog: %q", got)
	}
	if got := startupDialog("Do you trust the files in this folder?\r\n", prompt); got == "" {
		t.Fatal("a real trust dialog was ignored because of the prompt")
	}
}

func TestStartupDialogIgnoresTheBanner(t *testing.T) {
	banner := "▐▛███▜▌ClaudeCodev2.1.332\r\n▝▜█████▛▘Sonnet5.5withhigheffort·ClaudeMax\r\n"
	if got := startupDialog(banner, "the work order"); got != "" {
		t.Fatalf("the banner was treated as a dialog: %q", got)
	}
	refusal := "Error: Claude Code cannot be launched inside another Claude Code session.\r\nTo bypass this check, unset the CLAUDECODE environment variable.\r\n"
	if got := startupDialog(refusal, "the work order"); got == "" {
		t.Fatal("the nesting refusal was not seen")
	}
	if got := startupDialog("unset CLAUDECODE\r\n", "the work order"); got == "" {
		t.Fatal("the variable's name was not seen")
	}
}

func TestInteractiveFinalMessageFallbackGivesTheMarker(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "fallback")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("marker %q from %+v", outcome.Marker, outcome)
	}
}

func TestInteractiveUsageLimitIsNotABlock(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "limit")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker == harness.Blocked {
		t.Fatal("a usage limit was read as a block")
	}
	if outcome.RateLimit == nil {
		t.Fatalf("the usage limit was not recognised: %+v", outcome)
	}
	if outcome.RateLimit.ResetAt.IsZero() {
		t.Fatal("the reset time was not read")
	}
}

func TestInteractiveWaitsForBackgroundWork(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "background")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done || outcome.Turns != 2 {
		t.Fatalf("outcome %+v", outcome)
	}
	if _, err := os.Stat(filepath.Join(dir, "early-exit")); err == nil {
		t.Fatal("the session exited after the first Stop while background work was running")
	}
}

func TestInteractiveToolActivityComesFromTheTranscript(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "tools")
	_, events, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	var started, done []harness.Event
	for _, event := range events {
		switch event.Kind {
		case harness.EventToolUse:
			started = append(started, event)
		case harness.EventToolDone:
			done = append(done, event)
		}
	}
	if len(started) != 1 || started[0].Tool != "Bash" || !strings.Contains(started[0].Text, "go test") {
		t.Fatalf("tool starts %+v", started)
	}
	if len(done) != 1 || done[0].Took <= 0 {
		t.Fatalf("tool completions %+v", done)
	}
}

func TestInteractiveEscalatesAShutdownThatWillNotExit(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "escalate")
	start := time.Now()
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 15*time.Second {
		t.Fatal("shutdown escalation took too long")
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("a completed turn was lost: %+v", outcome)
	}
	if outcome.Exit == 0 {
		t.Fatalf("the process looked like it exited willingly: %+v", outcome)
	}
	if !strings.Contains(strings.Join(outcome.Degraded, "\n"), "terminated") {
		t.Fatalf("the escalation was not recorded: %v", outcome.Degraded)
	}
}

func TestInteractiveCancellationStopsPromptly(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "cancel")
	ctx, cancel := context.WithCancel(context.Background())
	session, err := interactiveHarness().Start(ctx, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	waitForFileWithin(t, filepath.Join(dir, "ready"), 10*time.Second)
	cancel()
	start := time.Now()
	done := make(chan struct{})
	go func() {
		for range session.Events() {
		}
		close(done)
	}()
	outcome, err := session.Wait()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("cancellation did not stop the session")
	}
	if outcome.Marker != harness.None || outcome.TimedOut || outcome.Exit == 0 {
		t.Fatalf("cancelled outcome %+v", outcome)
	}
}

func TestInteractiveCancellationReleasesABackpressuredPaste(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "no-read")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	spec := interactiveSpec(dir)
	// Far beyond both the argument limit and the terminal's input buffer, so a
	// child that never reads leaves the paste parked in Write.
	spec.Prompt = strings.Repeat("x", 64<<20)
	session, err := interactiveHarness().Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	waitForFileWithin(t, filepath.Join(dir, "ready"), 10*time.Second)
	time.Sleep(2 * time.Second)

	cancel()
	start := time.Now()
	stopped := make(chan struct{})
	go func() {
		for range session.Events() {
		}
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("cancellation did not release the blocked paste")
	}
	outcome, err := session.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("cancellation did not stop the session")
	}
	if outcome.Marker != harness.None || outcome.TimedOut || outcome.Exit == 0 {
		t.Fatalf("cancelled outcome %+v", outcome)
	}
}

func TestInteractiveRejectsPrintAndConflictingFlags(t *testing.T) {
	for _, extra := range [][]string{
		{"-p"},
		{"--print"},
		{"--input-format=stream-json"},
		{"--output-format", "stream-json"},
		{"--max-budget-usd=5"},
		{"--session-id", "abc"},
		{"-r", "abc"},
		{"--resume=abc"},
		{"-c"},
		{"--continue"},
		{"--fork-session"},
		{"--permission-mode", "dontAsk"},
		{"--background"},
		{"-pc"},
		{"-cp"},
		{"-r0d3c4f5e-1234-5678-9abc-def012345678"},
		{"-wname"},
		{"-dapi"},
	} {
		dir, _ := fakeInteractiveClaude(t, "success")
		spec := interactiveSpec(dir)
		spec.Extra = extra
		if _, _, err := runInteractive(t, spec); err == nil ||
			(!strings.Contains(err.Error(), "print-mode") && !strings.Contains(err.Error(), "conflicts")) {
			t.Fatalf("extra %v: error %v", extra, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
			t.Fatalf("extra %v launched Claude before validation", extra)
		}
	}

	dir, _ := fakeInteractiveClaude(t, "success")
	spec := interactiveSpec(dir)
	spec.SessionID = "not-a-uuid"
	if _, _, err := runInteractive(t, spec); err == nil || !strings.Contains(err.Error(), "UUID") {
		t.Fatalf("session ID error %v", err)
	}
}

func TestInteractiveAcceptsSeparateShortAndLongOptions(t *testing.T) {
	for _, extra := range [][]string{
		{"-x"},
		{"--name"},
		{"--name=value"},
		{"--verbose"},
	} {
		if err := validateInteractive(harness.Spec{Extra: extra}); err != nil {
			t.Fatalf("extra %v: %v", extra, err)
		}
	}
}

func almost(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestInteractiveWindowsComeFromTheStatusline(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "windows")
	outcome, events, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	before, after := outcome.BudgetBefore, outcome.Budget
	if before == nil || after == nil {
		t.Fatalf("before %+v after %+v", before, after)
	}
	if !almost(before.Session.Used, 0.20) || !almost(before.Weekly.Used, 0.10) {
		t.Fatalf("the mount sample was not the baseline: %+v", before)
	}
	if !almost(after.Session.Used, 0.35) || !almost(after.Weekly.Used, 0.12) {
		t.Fatalf("the final sample was not kept: %+v", after)
	}
	if !after.Session.ResetAt.Equal(time.Unix(fakeSessionReset, 0)) ||
		!after.Weekly.ResetAt.Equal(time.Unix(fakeWeeklyReset, 0)) ||
		after.Session.Length != harness.SessionWindow || after.Weekly.Length != harness.WeeklyWindow {
		t.Fatalf("windows %+v", after)
	}
	var budgets int
	for _, event := range events {
		if event.Kind == harness.EventBudget {
			budgets++
		}
	}
	if budgets != 2 {
		t.Fatalf("%d budget events, want 2", budgets)
	}
}

// A window at its limit is not a rejection: the final turn still decides.
func TestInteractiveFinalTurnAtTheWindowIsNotALimit(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "windows-final")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done || outcome.RateLimit != nil {
		t.Fatalf("outcome %+v", outcome)
	}
	if outcome.Budget == nil || !almost(outcome.Budget.Session.Used, 1) {
		t.Fatalf("budget %+v", outcome.Budget)
	}
	if outcome.BudgetBefore != nil {
		t.Fatalf("a post-request sample became a before window: %+v", outcome.BudgetBefore)
	}
}

func TestInteractiveUnknownLimitResetStaysUnknown(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "limit-unknown")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.RateLimit == nil {
		t.Fatalf("the limit was not recognized: %+v", outcome)
	}
	if !outcome.RateLimit.ResetAt.IsZero() {
		t.Fatalf("an unknown reset became %v", outcome.RateLimit.ResetAt)
	}
	if outcome.Marker == harness.Blocked {
		t.Fatal("a usage limit was read as a block")
	}
}

func TestInteractiveSpendingCapStopsTheSession(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "cap")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Exhausted == "" {
		t.Fatalf("the cap did not stop the session: %+v", outcome)
	}
	if outcome.RateLimit != nil {
		t.Fatalf("a spending cap became a waitable limit: %+v", outcome.RateLimit)
	}
	if outcome.CostUSD < spec.MaxBudgetUSD {
		t.Fatalf("cost %v did not include the observed subagent spend", outcome.CostUSD)
	}
	if outcome.Tokens.Total() == 0 {
		t.Fatal("the transcript's token count was lost")
	}
}

func TestInteractiveCapWithoutCostTelemetryIsAnError(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "no-cost")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	outcome, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "cost telemetry") {
		t.Fatalf("error %v, outcome %+v", err, outcome)
	}
}

func TestInteractiveMalformedCostTelemetryIsObservable(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "bad-cost")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	outcome, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "cost telemetry") {
		t.Fatalf("error %v, outcome %+v", err, outcome)
	}
	if !strings.Contains(strings.Join(outcome.Degraded, "\n"), "status line") {
		t.Fatalf("the malformed observation was not reported: %v", outcome.Degraded)
	}
}

func TestInteractiveCapStopsWhenCostDisappears(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "cost-then-window")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	spec.Timeout = 5 * time.Second
	outcome, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "cap") || !strings.Contains(err.Error(), "cost telemetry") {
		t.Fatalf("error %v, outcome %+v", err, outcome)
	}
	if outcome.Exhausted != "" {
		t.Fatalf("stopped telemetry was reported as exhausted: %+v", outcome)
	}
	if outcome.CostUSD != 0.2 {
		t.Fatalf("the last observed cost was lost: %+v", outcome)
	}
}

func TestInteractiveCapStopsWhenLaterCostCannotBeDecoded(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "cost-then-bad")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	spec.Timeout = 5 * time.Second
	outcome, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "cap") || !strings.Contains(err.Error(), "cost telemetry") {
		t.Fatalf("error %v, outcome %+v", err, outcome)
	}
	if outcome.Exhausted != "" {
		t.Fatalf("stopped telemetry was reported as exhausted: %+v", outcome)
	}
}

func TestInteractiveCapStopsWhenTranscriptUsageOutrunsCost(t *testing.T) {
	old := interactiveCostLag
	interactiveCostLag = 150 * time.Millisecond
	t.Cleanup(func() { interactiveCostLag = old })

	dir, _ := fakeInteractiveClaude(t, "cost-then-usage")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	spec.Timeout = 5 * time.Second
	outcome, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "cap") || !strings.Contains(err.Error(), "cost telemetry") {
		t.Fatalf("error %v, outcome %+v", err, outcome)
	}
	if outcome.Exhausted != "" {
		t.Fatalf("stopped telemetry was reported as exhausted: %+v", outcome)
	}
}

func TestInteractiveCapSurvivesCostThatKeepsArriving(t *testing.T) {
	old := interactiveCostLag
	interactiveCostLag = 150 * time.Millisecond
	t.Cleanup(func() { interactiveCostLag = old })

	dir, _ := fakeInteractiveClaude(t, "cost-kept")
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	spec.Timeout = 10 * time.Second
	outcome, _, err := runInteractive(t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Exhausted != "" {
		t.Fatalf("a below-cap session was reported as exhausted: %+v", outcome)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestInteractiveUncappedSessionIgnoresLostCost(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "cost-loss-done")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Marker != harness.Done {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestInteractiveManagedStatuslineRejectsACap(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "success")
	managed := filepath.Join(dir, "managed-settings.json")
	if err := os.WriteFile(managed, []byte(`{"statusLine":{"type":"command","command":"true"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH", managed)
	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	_, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "spending cap") {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
		t.Fatalf("Claude was launched without an enforceable cap: %v", err)
	}
}

func TestInteractiveManagedDropInStatuslineRejectsACap(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "success")
	dropIn := filepath.Join(dir, "managed-settings.d")
	if err := os.MkdirAll(dropIn, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropIn, "10-status.json"), []byte(`{"statusLine":{"type":"command","command":"true"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH", filepath.Join(dir, "managed-settings.json"))

	spec := interactiveSpec(dir)
	spec.MaxBudgetUSD = 1
	_, _, err := runInteractive(t, spec)
	if err == nil || !strings.Contains(err.Error(), "spending cap") {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
		t.Fatalf("Claude was launched without an enforceable cap: %v", err)
	}

	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	noted := false
	for _, note := range outcome.Degraded {
		if strings.Contains(note, "managed status line") {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("an uncapped session did not report the managed status line: %+v", outcome.Degraded)
	}
}

func TestInteractiveComposesTheAuthorsStatusline(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "compose")
	config := filepath.Join(dir, "config", "settings.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `{"statusLine":{"type":"command","command":"printf 'author status'"}}`
	if err := os.WriteFile(config, []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "statusline.out"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != "author status" {
		t.Fatalf("the author's status line was not rendered: %q", raw)
	}
	if outcome.CostUSD != 0.42 || outcome.Budget == nil || !almost(outcome.Budget.Session.Used, 0.30) {
		t.Fatalf("the composed status line was not collected: %+v", outcome)
	}
}

func TestInteractiveDoesNotWarmTheCache(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "success")
	outcome, _, err := runInteractive(t, interactiveSpec(dir))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Pings != 0 || outcome.PingTokens != (harness.Tokens{}) {
		t.Fatalf("interactive mode warmed the cache: pings %d tokens %+v", outcome.Pings, outcome.PingTokens)
	}
	tail, err := os.ReadFile(filepath.Join(dir, "stdin-tail"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tail), "control_request") || strings.Contains(string(tail), pingQuestion) {
		t.Fatalf("interactive mode sent a warming or inference request: %q", tail)
	}
}

func TestInteractiveRequiresHookCapableClaude(t *testing.T) {
	dir, _ := fakeInteractiveClaude(t, "old-version")
	_, _, err := runInteractive(t, interactiveSpec(dir))
	if err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("old version error %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
		t.Fatalf("an old Claude was launched interactively: %v", err)
	}
}

// --- the scripted claude executable -----------------------------------------

func fakeClaudeMain(scenario, dir string) int {
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-v") {
		version := TestedClaudeVersion
		if scenario == "old-version" {
			version = "2.0.0"
		}
		fmt.Printf("%s (Claude Code)\n", version)
		return 0
	}
	if raw, err := json.Marshal(args); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "args"), raw, 0o644)
	}

	tty := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
	if !tty {
		_ = os.WriteFile(filepath.Join(dir, "tty"), []byte("no"), 0o644)
		return 2
	}
	_ = os.WriteFile(filepath.Join(dir, "tty"), []byte("yes"), 0o644)

	switch scenario {
	case "trust":
		fmt.Print("Do you trust the files in this folder?\r\n ❯ 1. Yes, proceed\r\n   2. No, exit\r\n")
		time.Sleep(30 * time.Second)
		return 0
	case "auth":
		fmt.Print("Invalid API key · Please run /login\r\n")
		time.Sleep(time.Second)
		return 7
	case "unknown":
		fmt.Print("Do you want to accept the new permission rules? (y/n)\r\n")
		time.Sleep(30 * time.Second)
		return 0
	}

	if _, err := term.MakeRaw(int(os.Stdin.Fd())); err != nil {
		fmt.Fprintf(os.Stderr, "raw terminal: %v\r\n", err)
		return 3
	}
	if err := fakeForward(map[string]any{
		"hook_event_name": "SessionStart", "session_id": fakeSessionID,
		"source": "startup", "transcript_path": os.Getenv(fakePathEnv), "cwd": dir,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "SessionStart: %v\r\n", err)
		return 4
	}
	fmt.Print("? for shortcuts\r\n")
	_ = os.WriteFile(filepath.Join(dir, "ready"), []byte("ready"), 0o644)

	switch scenario {
	case "windows":
		// A real status line runs on mount, before the prompt is handed over.
		_ = fakeStatus(nil, pointer(20.0), pointer(10.0), true)
	case "compose":
		output, err := fakeComposedStatusline(args, map[string]any{
			"session_id": fakeSessionID,
			"cost":       map[string]any{"total_cost_usd": 0.42},
			"rate_limits": map[string]any{
				"five_hour": map[string]any{"used_percentage": 30.0, "resets_at": fakeSessionReset},
				"seven_day": map[string]any{"used_percentage": 15.0, "resets_at": fakeWeeklyReset},
			},
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "composed status line: %v\r\n", err)
			return 8
		}
		_ = os.WriteFile(filepath.Join(dir, "statusline.out"), []byte(output), 0o644)
	case "no-read":
		time.Sleep(60 * time.Second)
		return 0
	}

	prompt := positionalPrompt(args)
	if prompt == "" {
		pasted, ok := readBracketedPaste(os.Stdin)
		if !ok {
			return 5
		}
		_ = os.WriteFile(filepath.Join(dir, "paste"), []byte(pasted), 0o644)
		prompt = pasted
	}
	if scenario == "prompt-echo" {
		// The TUI renders the prompt before UserPromptSubmit reaches ploopy.
		fmt.Print(prompt + "\r\n")
		time.Sleep(300 * time.Millisecond)
	}
	if err := fakeForward(map[string]any{
		"hook_event_name": "UserPromptSubmit", "session_id": fakeSessionID, "prompt": prompt,
	}); err != nil {
		return 4
	}

	transcript := os.Getenv(fakePathEnv)
	switch scenario {
	case "fallback":
		fakeAssistant(transcript, "u1", "m1", "Working.")
		fakeStop("Finished.\n\nDONE", nil)
	case "limit":
		fakeStopFailure("You have reached your usage limit. It resets at 4pm.")
	case "limit-unknown":
		fakeStopFailure("You have reached your usage limit. Try again later.")
	case "windows":
		_ = fakeStatus(nil, pointer(35.0), pointer(12.0), true)
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "windows-final":
		_ = fakeStatus(pointer(0.5), pointer(100.0), pointer(80.0), true)
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "no-cost":
		_ = fakeStatus(nil, pointer(30.0), pointer(10.0), true)
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "bad-cost":
		_ = fakeForwardStatus(map[string]any{
			"session_id": fakeSessionID,
			"cost":       map[string]any{"total_cost_usd": "not-a-number"},
		})
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "cap":
		fakeSidechainAssistant(transcript, "u1", "m1", "Subagent work.")
		_ = fakeStatus(pointer(1.5), pointer(80.0), pointer(40.0), true)
	case "cost-then-window":
		_ = fakeStatus(pointer(0.2), pointer(10.0), pointer(5.0), true)
		_ = fakeStatus(nil, pointer(11.0), pointer(5.0), true)
	case "cost-then-bad":
		_ = fakeStatus(pointer(0.2), pointer(10.0), pointer(5.0), true)
		_ = fakeForwardStatus(map[string]any{
			"session_id": fakeSessionID,
			"cost":       map[string]any{"total_cost_usd": "not-a-number"},
		})
	case "cost-then-usage":
		_ = fakeStatus(pointer(0.2), pointer(10.0), pointer(5.0), true)
		time.Sleep(100 * time.Millisecond)
		fakeAssistant(transcript, "u1", "m1", "Working.")
	case "cost-kept":
		_ = fakeStatus(pointer(0.2), pointer(10.0), pointer(5.0), true)
		fakeAssistant(transcript, "u1", "m1", "Working.")
		for i := 0; i < 8; i++ {
			time.Sleep(50 * time.Millisecond)
			_ = fakeStatus(pointer(0.2+0.01*float64(i)), pointer(10.0), pointer(5.0), true)
		}
		fakeStop("Done.\n\nDONE", nil)
	case "cost-loss-done":
		_ = fakeStatus(pointer(0.2), pointer(10.0), pointer(5.0), true)
		_ = fakeStatus(nil, pointer(11.0), pointer(5.0), true)
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "background":
		fakeAssistant(transcript, "u1", "m1", "Working on it.")
		fakeStop("Still working.", []map[string]any{{"id": "task-1", "type": "local_agent", "status": "running"}})
		got := startEOTReader(os.Stdin)
		select {
		case <-got:
			_ = os.WriteFile(filepath.Join(dir, "early-exit"), []byte("left too soon"), 0o644)
			return 0
		case <-time.After(300 * time.Millisecond):
		}
		fakeAssistant(transcript, "u2", "m2", "Finished.\n\nDONE")
		fakeStop("Finished.\n\nDONE", []map[string]any{{"id": "task-1", "type": "local_agent", "status": "completed"}})
		select {
		case <-got:
		case <-time.After(10 * time.Second):
			return 6
		}
	case "tools":
		fakeTool(transcript, "u1", "m1")
		fakeAssistant(transcript, "u3", "m2", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
	case "escalate":
		signal.Ignore(syscall.SIGTERM)
		fakeAssistant(transcript, "u1", "m1", "Done.\n\nDONE")
		fakeStop("Done.\n\nDONE", nil)
		time.Sleep(60 * time.Second)
		return 0
	case "cancel":
		fakeAssistant(transcript, "u1", "m1", "Working.")
		time.Sleep(60 * time.Second)
		return 0
	default:
		fakeAssistant(transcript, "u1", "m1", "Implemented the unit.\n\nDONE")
		fakeStop("Implemented the unit.\n\nDONE", nil)
	}

	waitForEOT(os.Stdin)
	return 0
}

func fakeForward(event map[string]any) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return ForwardHook(os.Getenv(HookEndpointEnv), os.Getenv(HookTokenEnv), bytes.NewReader(raw))
}

func fakeStopFailure(last string) {
	_ = fakeForward(map[string]any{
		"hook_event_name": "StopFailure", "session_id": fakeSessionID,
		"error": "rate_limit", "last_assistant_message": last,
	})
}

func fakeStop(last string, tasks []map[string]any) {
	event := map[string]any{
		"hook_event_name": "Stop", "session_id": fakeSessionID, "last_assistant_message": last,
	}
	if tasks != nil {
		event["background_tasks"] = tasks
	}
	_ = fakeForward(event)
}

func fakeAssistant(path, uuid, messageID, text string) {
	record := map[string]any{
		"type": "assistant", "uuid": uuid, "sessionId": fakeSessionID,
		"requestId": "req_" + messageID, "apiBlockIndex": 0,
		"message": map[string]any{
			"id": messageID,
			"usage": map[string]any{
				"input_tokens": 10, "output_tokens": 2,
			},
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
	fakeWriteTranscript(path, record)
}

// fakeSidechainAssistant writes a subagent's message, whose usage belongs to
// the session the same way its spend does.
func fakeSidechainAssistant(path, uuid, messageID, text string) {
	record := map[string]any{
		"type": "assistant", "uuid": uuid, "sessionId": fakeSessionID,
		"requestId": "req_" + messageID, "apiBlockIndex": 0,
		"isSidechain": true,
		"message": map[string]any{
			"id": messageID,
			"usage": map[string]any{
				"input_tokens": 30, "output_tokens": 7,
			},
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
	fakeWriteTranscript(path, record)
}

func fakeTool(path, uuid, messageID string) {
	use := map[string]any{
		"type": "assistant", "uuid": uuid, "sessionId": fakeSessionID,
		"requestId": "req_" + messageID, "apiBlockIndex": 0,
		"timestamp": "2026-11-26T10:00:00Z",
		"message": map[string]any{
			"id": messageID,
			"usage": map[string]any{
				"input_tokens": 10, "output_tokens": 2,
			},
			"content": []any{map[string]any{
				"type": "tool_use", "id": "toolu_1", "name": "Bash",
				"input": map[string]any{"command": "go test ./..."},
			}},
		},
	}
	result := map[string]any{
		"type": "user", "uuid": "u2", "sessionId": fakeSessionID,
		"timestamp": "2026-11-26T10:00:02Z",
		"message": map[string]any{
			"role": "user",
			"content": []any{map[string]any{
				"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok",
			}},
		},
	}
	fakeWriteTranscript(path, use, result)
}

func fakeWriteTranscript(path string, records ...any) {
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			continue
		}
		_, _ = file.Write(append(line, '\n'))
	}
	_ = file.Close()
}

func positionalPrompt(args []string) string {
	for i, arg := range args {
		if arg == "--" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func readBracketedPaste(r io.Reader) (string, bool) {
	start := []byte("\x1b[200~")
	end := []byte("\x1b[201~")
	var seen []byte
	one := make([]byte, 1)
	for !bytes.Contains(seen, start) {
		if _, err := r.Read(one); err != nil {
			return "", false
		}
		seen = append(seen, one[0])
	}
	content := append([]byte(nil), seen[bytes.Index(seen, start)+len(start):]...)
	for !bytes.HasSuffix(content, end) {
		if _, err := r.Read(one); err != nil {
			return "", false
		}
		content = append(content, one[0])
	}
	return string(content[:len(content)-len(end)]), true
}

func startEOTReader(r io.Reader) <-chan struct{} {
	got := make(chan struct{}, 1)
	go func() {
		one := make([]byte, 1)
		for {
			n, err := r.Read(one)
			if n == 1 && one[0] == 0x04 {
				got <- struct{}{}
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return got
}

// waitForEOT returns on the second Ctrl-D, as Claude Code leaves only when
// "Press Ctrl-D again to exit" is answered.
func waitForEOT(r io.Reader) {
	var extra []byte
	one := make([]byte, 1)
	eots := 0
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == 0x04 {
				eots++
				if eots == 2 {
					break
				}
				continue
			}
			extra = append(extra, one[0])
		}
		if err != nil {
			break
		}
	}
	if dir := os.Getenv(fakeDirEnv); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, "stdin-tail"), extra, 0o644)
	}
}
