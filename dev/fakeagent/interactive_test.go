package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Torwalt/ploopy/internal/harness"
	"github.com/Torwalt/ploopy/internal/harness/claude"
	"github.com/Torwalt/ploopy/internal/harness/fake"
	"github.com/Torwalt/ploopy/internal/history"
	"github.com/Torwalt/ploopy/internal/loop"
	"github.com/Torwalt/ploopy/internal/plan"
	"github.com/Torwalt/ploopy/internal/state"
)

const interactivePlan = `---
test: no
---

# Pass

Preamble.

## Stage 1 — Only

### 1.1 One

**Goal:** write the first line.

**Done when:** it is committed.
`

type silentReporter struct{}

func (*silentReporter) Say(string, ...any)               {}
func (*silentReporter) Fail(string, ...any)              {}
func (*silentReporter) UnitStart(plan.Unit, int, string) {}
func (*silentReporter) UnitDone(plan.Unit, loop.Verdict) {}
func (*silentReporter) Event(harness.Event)              {}

func requireInteractiveHost(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("interactive sessions need linux or darwin")
	}
}

func interactiveSandbox(t *testing.T, scenario string) string {
	t.Helper()
	requireInteractiveHost(t)
	dir := sandbox(t, scenario)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH", filepath.Join(dir, "no-managed-settings.json"))
	return dir
}

func interactiveClaudeHarness() *claude.Harness {
	h := claude.New()
	h.Interactive = true
	return h
}

func supervisorRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "work")
	git(t, root, "config", "user.name", "Test")
	git(t, root, "config", "user.email", "test@example.com")
	writeFileForTest(t, filepath.Join(root, "AGENTS.md"), "# rules\n")
	writeFileForTest(t, filepath.Join(root, "docs/plans/PASS.md"), interactivePlan)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "first")
	return root
}

func newInteractiveLoop(t *testing.T, root string, h harness.Harness, tune func(*loop.Options)) *loop.Loop {
	t.Helper()
	opts := loop.Options{
		PlanPath:     "docs/plans/PASS.md",
		Harness:      h,
		Model:        h.Models()[0],
		Effort:       "high",
		Retries:      0,
		BlockRetries: 0,
		Skill:        "---\nname: plan-unit\n---\n\n# skill body\n",
		BaseContext:  []string{"AGENTS.md"},
		History:      history.Path(filepath.Join(root, ".git")),
		Branch:       "work",
		VerifyCmd:    "test ! -e BROKEN",
		Now:          time.Now,
	}
	if tune != nil {
		tune(&opts)
	}
	l, err := loop.New(root, opts, &silentReporter{})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func loadInteractiveState(t *testing.T, root string) *state.State {
	t.Helper()
	s, err := state.Load(filepath.Join(root, "docs/plans/PASS.state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func waitForGlob(t *testing.T, dir, pattern string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		if len(matches) > 0 {
			return matches[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never matched %s", dir, pattern)
	return ""
}

func awaitResult(t *testing.T, results <-chan loop.Result, limit time.Duration) loop.Result {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(limit):
		t.Fatal("the run did not finish")
		return loop.Result{}
	}
}

func awaitSession(t *testing.T, session harness.Session, limit time.Duration) (harness.Outcome, error) {
	t.Helper()
	type waited struct {
		outcome harness.Outcome
		err     error
	}
	done := make(chan waited, 1)
	go func() {
		outcome, err := session.Wait()
		done <- waited{outcome, err}
	}()
	select {
	case got := <-done:
		return got.outcome, got.err
	case <-time.After(limit):
		t.Fatal("the session did not finish")
		return harness.Outcome{}, nil
	}
}

func drainEvents(session harness.Session) {
	go func() {
		for range session.Events() {
		}
	}()
}

// TestInteractiveSupervisorLandsACommittedUnit is the full path: the loop
// starts a native session, the fake commits, and the repository judges it.
func TestInteractiveSupervisorLandsACommittedUnit(t *testing.T) {
	interactiveSandbox(t, `
[claude]
seconds = 0
cost = 0.42
outcome = "done"
`)
	root := supervisorRepo(t)
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), nil)

	result := l.Run(context.Background())
	if result.Status != "done" {
		t.Fatalf("run %+v", result)
	}
	s := loadInteractiveState(t, root)
	entry := s.Entry("1.1")
	if entry == nil || entry.Status != state.Landed || entry.Attempts != 1 {
		t.Fatalf("unit 1.1 is %+v", entry)
	}
	if log := git(t, root, "log", "--format=%s"); !strings.Contains(log, "Do unit 1.1") {
		t.Fatalf("the unit's commit is missing:\n%s", log)
	}
	work, err := os.ReadFile(filepath.Join(root, "work.txt"))
	if err != nil || !strings.Contains(string(work), "unit 1.1 by claude") {
		t.Fatalf("work.txt %q, error %v", work, err)
	}

	records, err := history.Load(history.Path(filepath.Join(root, ".git")))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range records {
		if record.Unit == "1.1" && record.Transport == harness.TransportInteractive {
			found = true
		}
	}
	if !found {
		t.Fatalf("the session history has no interactive record: %+v", records)
	}
}

func TestInteractiveSupervisorRejectsAFalseDoneWithoutACommit(t *testing.T) {
	interactiveSandbox(t, `
[claude]
seconds = 0
cost = 0
outcome = "false-done"
`)
	root := supervisorRepo(t)
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), nil)

	result := l.Run(context.Background())
	if result.Status != "failed" || !strings.Contains(result.Message, "nothing was committed") {
		t.Fatalf("run %+v", result)
	}
	if status := loadInteractiveState(t, root).Status("1.1"); status != state.Pending {
		t.Fatalf("a false DONE left the unit %q, want open", status)
	}
}

func TestInteractiveSupervisorWaitsOutALimitWithoutSpendingAnAttempt(t *testing.T) {
	dir := interactiveSandbox(t, `
[claude]
seconds = 0
session_used = 0.40
session_resets_in = "2h"
weekly_used = 0.51
weekly_resets_in = "96h"
outcome = "limit-unknown"
`)
	const wait = 7 * time.Minute
	var slept []time.Duration
	root := supervisorRepo(t)
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), func(o *loop.Options) {
		o.LimitWait = wait
		o.Sleep = func(_ context.Context, d time.Duration) error {
			slept = append(slept, d)
			return os.WriteFile(filepath.Join(dir, "scenario.toml"), []byte(`
[claude]
seconds = 0
session_used = 0.40
session_resets_in = "2h"
weekly_used = 0.51
weekly_resets_in = "96h"
outcome = "done"
`), 0o644)
		}
	})

	result := l.Run(context.Background())
	if result.Status != "done" {
		t.Fatalf("run %+v", result)
	}
	if len(slept) != 1 || slept[0] != wait {
		t.Fatalf("slept %v, want one wait of %s", slept, wait)
	}
	entry := loadInteractiveState(t, root).Entry("1.1")
	if entry == nil || entry.Status != state.Landed || entry.Attempts != 1 {
		t.Fatalf("a limit spent an attempt: %+v", entry)
	}

	records, err := history.Load(history.Path(filepath.Join(root, ".git")))
	if err != nil {
		t.Fatal(err)
	}
	limited := false
	for _, record := range records {
		if record.Unit == "1.1" && record.Verdict == "limit" && record.Transport == harness.TransportInteractive {
			limited = true
		}
	}
	if !limited {
		t.Fatalf("the limit was not recorded interactively: %+v", records)
	}
}

func commitForSecondary(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("unit 1.1 by secondary\n"), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"add", "work.txt"}, {"commit", "-q", "-m", "Do unit 1.1"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return &execError{args: args, out: out, err: err}
		}
	}
	return nil
}

type execError struct {
	args []string
	out  []byte
	err  error
}

func (e *execError) Error() string {
	return strings.Join(e.args, " ") + ": " + e.err.Error() + "\n" + string(e.out)
}

func TestInteractiveSupervisorReroutesALimitToTheSecondary(t *testing.T) {
	interactiveSandbox(t, `
[claude]
seconds = 0
session_used = 0.40
session_resets_in = "2h"
weekly_used = 0.51
weekly_resets_in = "96h"
outcome = "limit-unknown"
`)
	root := supervisorRepo(t)
	secondary := fake.New(fake.Step{Do: commitForSecondary, Outcome: harness.Outcome{Marker: harness.Done}})
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), func(o *loop.Options) {
		o.Secondary = &loop.Agent{Harness: secondary, Effort: "high"}
	})

	result := l.Run(context.Background())
	if result.Status != "done" {
		t.Fatalf("run %+v", result)
	}
	if secondary.Started() != 1 {
		t.Fatalf("the secondary ran %d sessions, want 1", secondary.Started())
	}
	entry := loadInteractiveState(t, root).Entry("1.1")
	if entry == nil || entry.Status != state.Landed || entry.Attempts != 1 {
		t.Fatalf("the rerouted unit is %+v", entry)
	}
}

func TestInteractiveCompletedTurnAtCancellationIsJudged(t *testing.T) {
	dir := interactiveSandbox(t, `
[claude]
seconds = 0
cost = 0.42
outcome = "done"
hold = "after-stop"
`)
	root := supervisorRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), nil)

	results := make(chan loop.Result, 1)
	go func() { results <- l.Run(ctx) }()
	waitForGlob(t, dir, "stopped-*")
	cancel()
	awaitResult(t, results, 15*time.Second)

	entry := loadInteractiveState(t, root).Entry("1.1")
	if entry == nil || entry.Status != state.Landed || entry.Attempts != 1 {
		t.Fatalf("a completed turn cut by the stop was not judged: %+v", entry)
	}
	if log := git(t, root, "log", "--format=%s"); !strings.Contains(log, "Do unit 1.1") {
		t.Fatalf("the completed turn's commit was lost:\n%s", log)
	}
}

func TestInteractiveCutOffTurnIsRecordedAsInterrupted(t *testing.T) {
	dir := interactiveSandbox(t, `
[claude]
seconds = 0
outcome = "dirty"
hold = "before-stop"
`)
	root := supervisorRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), nil)

	results := make(chan loop.Result, 1)
	go func() { results <- l.Run(ctx) }()
	waitForGlob(t, dir, "hold-*")
	cancel()
	awaitResult(t, results, 15*time.Second)

	if entry := loadInteractiveState(t, root).Entry("1.1"); entry != nil {
		t.Fatalf("a cut-off session was recorded as an attempt: %+v", entry)
	}
	records, err := history.Load(history.Path(filepath.Join(root, ".git")))
	if err != nil {
		t.Fatal(err)
	}
	interrupted := false
	for _, record := range records {
		if record.Unit == "1.1" && record.Verdict == "interrupted" && record.Transport == harness.TransportInteractive {
			interrupted = true
		}
	}
	if !interrupted {
		t.Fatalf("the cut-off turn is not in the history: %+v", records)
	}
	if status := strings.TrimSpace(git(t, root, "status", "--porcelain")); !strings.Contains(status, "work.txt") {
		t.Fatalf("the cut-off session's work is gone:\n%s", status)
	}
}

func TestInteractiveTimeoutFailsTheUnit(t *testing.T) {
	interactiveSandbox(t, `
[claude]
seconds = 0
outcome = "false-done"
hold = "before-stop"
`)
	root := supervisorRepo(t)
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), func(o *loop.Options) {
		o.Timeout = time.Second
	})

	result := l.Run(context.Background())
	if result.Status != "failed" || !strings.Contains(result.Message, "wall clock") {
		t.Fatalf("run %+v", result)
	}
}

func TestInteractiveTelemetryFailureIsExplicit(t *testing.T) {
	interactiveSandbox(t, `
[claude]
seconds = 0
cost = 0
outcome = "done"
`)
	root := supervisorRepo(t)
	l := newInteractiveLoop(t, root, interactiveClaudeHarness(), func(o *loop.Options) {
		o.MaxBudgetUSD = 1
	})

	result := l.Run(context.Background())
	if result.Status != "failed" ||
		!strings.Contains(result.Message, "spending cap") ||
		!strings.Contains(result.Message, "cost telemetry") {
		t.Fatalf("an unenforceable cap was not an explicit failure: %+v", result)
	}
}

// Two native sessions share a host but not logs, hooks, transcripts or their
// process trees. Cancelling one leaves the other untouched.
func TestSimultaneousInteractiveSessionsStayIsolated(t *testing.T) {
	dir := interactiveSandbox(t, `
[claude]
seconds = 0
outcome = "done"
hold = "before-stop"
`)
	for _, id := range []string{
		"2c1a0f4e-6b1d-4b2a-9c3e-0a5d7f8e9b10",
		"7f4b2d1c-8e3a-4d5f-a6b7-c8d9e0f1a2b3",
	} {
		if _, err := uuid.Parse(id); err != nil {
			t.Fatal(err)
		}
	}

	firstRepo := fakeRepo(t)
	secondRepo := fakeRepo(t)
	firstLog := filepath.Join(dir, "first.log")
	secondLog := filepath.Join(dir, "second.log")
	first, cancelFirst := startNative(t, firstRepo, "2c1a0f4e-6b1d-4b2a-9c3e-0a5d7f8e9b10", firstLog)
	defer cancelFirst()
	second, cancelSecond := startNative(t, secondRepo, "7f4b2d1c-8e3a-4d5f-a6b7-c8d9e0f1a2b3", secondLog)
	defer cancelSecond()

	waitForGlob(t, dir, "hold-2c1a0f4e-*")
	waitForGlob(t, dir, "hold-7f4b2d1c-*")
	secondPID := readPID(t, filepath.Join(dir, "pid-7f4b2d1c-8e3a-4d5f-a6b7-c8d9e0f1a2b3"))

	drainEvents(first)
	drainEvents(second)
	cancelFirst()
	if _, err := awaitSession(t, first, 15*time.Second); err != nil {
		t.Fatal(err)
	}

	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(secondPID, 0); err != nil {
		t.Fatalf("killing one session took the other's tree: %v", err)
	}

	for _, tc := range []struct {
		log   string
		id    string
		other string
	}{
		{firstLog, "2c1a0f4e-6b1d-4b2a-9c3e-0a5d7f8e9b10", "7f4b2d1c-8e3a-4d5f-a6b7-c8d9e0f1a2b3"},
		{secondLog, "7f4b2d1c-8e3a-4d5f-a6b7-c8d9e0f1a2b3", "2c1a0f4e-6b1d-4b2a-9c3e-0a5d7f8e9b10"},
	} {
		hooks, err := os.ReadFile(hookLog(tc.log))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(hooks), tc.id) {
			t.Fatalf("the session did not see its own hooks:\n%s", hooks)
		}
		if strings.Contains(string(hooks), tc.other) {
			t.Fatalf("a session read another session's hooks:\n%s", hooks)
		}
	}

	cancelSecond()
	if _, err := awaitSession(t, second, 15*time.Second); err != nil {
		t.Fatal(err)
	}
}

func startNative(t *testing.T, dir, id, logPath string) (harness.Session, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	session, err := interactiveClaudeHarness().Start(ctx, harness.Spec{
		Prompt: "do the unit", Dir: dir, Model: "sonnet", Effort: "high",
		SessionID: id, Timeout: 30 * time.Second, LogPath: logPath,
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	return session, cancel
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

func hookLog(raw string) string {
	return strings.TrimSuffix(raw, filepath.Ext(raw)) + ".hooks.jsonl"
}
