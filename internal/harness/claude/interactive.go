package claude

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Torwalt/ploopy/internal/harness"
)

// Interactive mode runs the installed claude CLI on a real terminal instead of
// asking it for stream-json. The prompt argument is preferred; a work order too
// large for one argument goes in as bracketed paste once the session is ready.
const (
	maxPromptArgument = 64 << 10

	interactiveStartupTimeout = 30 * time.Second
	interactiveReadyMinimum   = 100 * time.Millisecond
	interactiveReadyQuiet     = 400 * time.Millisecond
	interactiveDrain          = 150 * time.Millisecond
	interactiveExitGap        = 300 * time.Millisecond
	interactiveExitGrace      = 2 * time.Second
	interactiveKillGrace      = 2 * time.Second
	interactiveTerminalTail   = 16 << 10
)

// interactiveCostLag is how long a capped session waits, after the transcript
// reports usage, for a cost sample before treating telemetry as stopped. It is
// a variable so tests can shorten the wait.
var interactiveCostLag = 30 * time.Second

// startInteractive chooses a genuine terminal session over the print transport.
// It is a construction-time setting.
func (h *Harness) startInteractive(ctx context.Context, spec harness.Spec) (harness.Session, error) {
	if err := validateInteractive(spec); err != nil {
		return nil, err
	}
	id := spec.SessionID
	if id == "" {
		id = uuid.NewString()
	} else if _, err := uuid.Parse(id); err != nil {
		return nil, fmt.Errorf("claude: session ID %q is not a UUID: %w", id, err)
	}
	if strings.ContainsRune(spec.Prompt, 0) {
		return nil, errors.New("claude: the prompt contains a NUL byte")
	}

	if err := CheckHookSupport(ctx); err != nil {
		return nil, err
	}
	statusline, userStatusline, telemetryNote, err := interactiveStatusline(spec)
	if err != nil {
		return nil, err
	}
	collector, err := NewHookCollector(HookOptions{SessionID: id, LogPath: hookLogPath(spec.LogPath)})
	if err != nil {
		return nil, err
	}
	settings := interactiveSettings(collector, statusline)
	if settings == "" {
		collector.Close()
		return nil, errors.New("claude: could not install the lifecycle hooks interactive mode needs")
	}
	argv := interactiveArgv(spec, id, settings)
	env := collector.Env()
	if userStatusline != nil {
		env = append(env, StatuslineCommandEnv+"="+userStatusline.Command)
	}

	runCtx, cancel := context.WithCancel(ctx)
	paste := len(spec.Prompt) > maxPromptArgument
	proc, err := harness.StartPTY(runCtx, argv, harness.PTYOptions{
		Dir:     spec.Dir,
		Env:     env,
		LogPath: spec.LogPath,
		Timeout: spec.Timeout,
		Grace:   interactiveKillGrace,
	})
	if err != nil {
		cancel()
		collector.Close()
		return nil, err
	}

	s := &interactiveSession{
		proc:          proc,
		collector:     collector,
		id:            id,
		prompt:        spec.Prompt,
		paste:         paste,
		events:        make(chan harness.Event, 64),
		done:          make(chan struct{}),
		exited:        make(chan struct{}),
		supervised:    make(chan struct{}),
		readerDone:    make(chan struct{}),
		runCtx:        runCtx,
		cancel:        cancel,
		parent:        ctx,
		startedAt:     time.Now(),
		capUSD:        spec.MaxBudgetUSD,
		telemetryNote: telemetryNote,
	}
	s.wg.Add(1)
	go s.readTerminal()
	go s.supervise()
	if statusline != nil {
		s.wg.Add(1)
		go s.watchStatus()
	}
	if spec.MaxBudgetUSD > 0 {
		s.wg.Add(1)
		go s.watchCostLag()
	}
	go s.reap()
	return s, nil
}

// interactiveStatusline decides how native cost and usage telemetry is
// collected. A managed status line cannot be replaced, so a requested cap is
// refused rather than silently left unenforced.
func interactiveStatusline(spec harness.Spec) (collector, user *statuslineSetting, note string, err error) {
	managed, err := managedStatusline()
	if err != nil {
		return unreadableStatusline(spec, "Claude's managed status line", err)
	}
	if managed != nil {
		if spec.MaxBudgetUSD > 0 {
			return nil, nil, "", fmt.Errorf("claude: a $%g spending cap needs native cost telemetry, but a managed status line takes precedence over ploopy's collector; run without the cap or remove the managed statusLine", spec.MaxBudgetUSD)
		}
		return nil, nil, "Claude's managed status line takes precedence; native cost and usage windows are unknown", nil
	}
	user, err = existingStatusline(spec.Dir)
	if err != nil {
		return unreadableStatusline(spec, "Claude's status line settings", err)
	}
	if user == nil {
		return &statuslineSetting{}, nil, "", nil
	}
	return user, user, "", nil
}

// unreadableStatusline leaves an existing status line untouched and says the
// measurement is unavailable. A cap, which cannot be left unenforced, stops.
func unreadableStatusline(spec harness.Spec, what string, cause error) (collector, user *statuslineSetting, note string, err error) {
	if spec.MaxBudgetUSD > 0 {
		return nil, nil, "", fmt.Errorf("claude: a $%g spending cap needs native cost telemetry: %w", spec.MaxBudgetUSD, cause)
	}
	return nil, nil, what + " could not be read, so native cost and usage windows are unknown: " + cause.Error(), nil
}

// validateInteractive refuses settings that would start another transport or a
// different session. A spending cap is handled by the adapter's telemetry.
func validateInteractive(spec harness.Spec) error {
	for _, arg := range spec.Extra {
		name := arg
		if i := strings.IndexByte(name, '='); i >= 0 {
			name = name[:i]
		}
		switch name {
		case "-p", "--print", "--input-format", "--output-format", "--max-budget-usd",
			"--no-session-persistence", "--include-partial-messages", "--forward-subagent-text",
			"--permission-prompts", "--replay-user-messages":
			return fmt.Errorf("claude: %s is a print-mode option and cannot be used interactively", arg)
		case "--session-id", "-r", "--resume", "-c", "--continue", "--fork-session",
			"--from-pr", "--teleport", "--bg", "--background", "-w", "--worktree",
			"--tmux", "--desktop", "--cloud", "--remote-control", "--permission-mode",
			"--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "--settings":
			return fmt.Errorf("claude: %s conflicts with the interactive session ploopy starts", arg)
		}
		// The CLI expands clusters such as -pc to -p -c and -r<id> to
		// --resume <id>, so refusing the whole form is the only rule that
		// cannot start print mode, resume, or create a worktree by accident.
		if len(arg) > 2 && arg[0] == '-' && !strings.HasPrefix(arg, "--") {
			return fmt.Errorf("claude: %s bundles short options or attaches a short value, which conflicts with the interactive session ploopy starts; pass separate short options or the long --name=value form", arg)
		}
	}
	return nil
}

func interactiveArgv(spec harness.Spec, id, settings string) []string {
	argv := []string{"claude", "--permission-mode", "bypassPermissions"}
	if spec.Model != "" {
		argv = append(argv, "--model", spec.Model)
	}
	if spec.Effort != "" {
		argv = append(argv, "--effort", spec.Effort)
	}
	argv = append(argv, "--session-id", id)
	if spec.Title != "" {
		argv = append(argv, "--name", spec.Title)
	}
	if len(spec.Deny) > 0 {
		argv = append(argv, "--disallowedTools")
		argv = append(argv, spec.Deny...)
	}
	argv = append(argv, "--settings", settings)
	argv = append(argv, spec.Extra...)
	if spec.Prompt != "" && len(spec.Prompt) <= maxPromptArgument {
		argv = append(argv, "--", spec.Prompt)
	}
	return argv
}

// hookLogPath keeps the durable lifecycle JSONL beside the raw PTY log rather
// than mixing terminal bytes into it.
func hookLogPath(logPath string) string {
	if logPath == "" {
		return ""
	}
	return strings.TrimSuffix(logPath, filepath.Ext(logPath)) + ".hooks.jsonl"
}

type interactiveSession struct {
	proc      *harness.PTY
	collector *HookCollector
	id        string
	prompt    string
	paste     bool

	events     chan harness.Event
	done       chan struct{}
	exited     chan struct{}
	supervised chan struct{}
	readerDone chan struct{}
	runCtx     context.Context
	cancel     context.CancelFunc
	parent     context.Context
	startedAt  time.Time

	wg            sync.WaitGroup
	exitOnce      sync.Once
	exitedOnce    sync.Once
	finishedOnce  sync.Once
	telemetryOnce sync.Once

	mu          sync.Mutex
	terminal    []byte
	lastOutput  time.Time
	sessionSeen bool
	accepted    bool
	forced      bool
	stops       int
	stopFailure *Hook
	failed      error

	capUSD         float64
	telemetryNote  string
	statusBefore   *harness.Budget
	statusBudget   *harness.Budget
	statusCost     float64
	statusCostSeen bool
	costPending    time.Time
	capped         bool

	transcriptMu sync.Mutex
	transcript   *Transcript

	exit     int
	timedOut bool
	outcome  harness.Outcome
	err      error
}

func (s *interactiveSession) Events() <-chan harness.Event { return s.events }

func (s *interactiveSession) Kill() {
	s.cancel()
	s.proc.Kill()
}

func (s *interactiveSession) Wait() (harness.Outcome, error) {
	<-s.done
	return s.outcome, s.err
}

// reap waits for the child once, releases every reader around it, then turns
// what the hooks and transcript left into an outcome.
func (s *interactiveSession) reap() {
	defer close(s.done)
	s.exit, s.timedOut = s.proc.Wait()
	s.exitedOnce.Do(func() { close(s.exited) })

	s.collector.Close()
	<-s.supervised

	// The last transcript record can arrive with the process's last write.
	if !s.timedOut {
		time.Sleep(interactiveDrain)
	}
	s.cancel()

	select {
	case <-s.readerDone:
	case <-time.After(250 * time.Millisecond):
		s.proc.Close()
		<-s.readerDone
	}
	s.proc.Close()
	s.wg.Wait()

	s.finish()
	close(s.events)
}

func (s *interactiveSession) readTerminal() {
	defer close(s.readerDone)
	defer s.wg.Done()
	buf := make([]byte, 32*1024)
	for {
		n, err := s.proc.Read(buf)
		if n > 0 {
			s.sawOutput(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// watchStatus applies the native statusline observations: subscription
// windows, the native cost estimate, and the cap the author asked for.
func (s *interactiveSession) watchStatus() {
	defer s.wg.Done()
	for {
		status, ok := s.collector.NextStatus(s.runCtx)
		if !ok {
			return
		}
		s.applyStatus(status)
	}
}

func (s *interactiveSession) applyStatus(status Status) {
	s.mu.Lock()
	// A sample taken before the prompt was handed over is a real before
	// observation. The first sample after it is not: it may already include
	// the request's consumption.
	if status.Budget != nil {
		if !s.accepted && s.statusBefore == nil {
			s.statusBefore = status.Budget
		}
		s.statusBudget = status.Budget
	}
	if status.HasCost {
		s.statusCost = status.CostUSD
		s.statusCostSeen = true
		s.costPending = time.Time{}
	}
	crossed := s.capUSD > 0 && status.HasCost && status.CostUSD >= s.capUSD && !s.capped
	if crossed {
		s.capped = true
		s.outcome.Exhausted = fmt.Sprintf("the session reached the spending cap of $%g ploopy set", s.capUSD)
	}
	// Once the cap has a first cost sample, the spend is only enforceable
	// while cost keeps arriving. A sample without a cost, or one that could
	// not be decoded, means the estimate stopped and the session must stop.
	stopped := s.capUSD > 0 && s.statusCostSeen && !s.capped && (!status.HasCost || status.Unreadable)
	budget := status.Budget
	cost, hasCost := status.CostUSD, status.HasCost
	s.mu.Unlock()

	switch {
	case stopped:
		s.failCostTelemetry()
	case crossed:
		s.stopAtCap()
	}
	if budget != nil {
		select {
		case s.events <- harness.Event{Kind: harness.EventBudget, Budget: budget}:
		case <-s.runCtx.Done():
			return
		}
	}
	if hasCost {
		select {
		case s.events <- harness.Event{Kind: harness.EventUsage, CostUSD: cost}:
		case <-s.runCtx.Done():
		}
	}
}

// watchCostLag stops a capped session when transcript usage arrives but no
// cost sample follows. Statusline observations themselves are checked in
// applyStatus, so a long tool run without new usage does not trip this.
func (s *interactiveSession) watchCostLag() {
	defer s.wg.Done()
	poll := interactiveCostLag / 4
	if poll < 10*time.Millisecond {
		poll = 10 * time.Millisecond
	}
	if poll > 250*time.Millisecond {
		poll = 250 * time.Millisecond
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-s.runCtx.Done():
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		pending := s.costPending
		stopped := s.capUSD > 0 && s.statusCostSeen && !s.capped &&
			!pending.IsZero() && time.Since(pending) >= interactiveCostLag
		s.mu.Unlock()
		if stopped {
			s.failCostTelemetry()
			return
		}
	}
}

// noteTranscriptUsage arms the cost deadline for a capped session that has
// already seen a cost sample. The earliest unsatisfied usage is kept, so a
// steady stream of requests cannot postpone the failure forever.
func (s *interactiveSession) noteTranscriptUsage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.capUSD <= 0 || !s.statusCostSeen || s.capped {
		return
	}
	if s.costPending.IsZero() {
		s.costPending = time.Now()
	}
}

// failCostTelemetry stops the session the way the cap does, but without
// claiming the cap was reached: the spend is unknown, not exhausted.
func (s *interactiveSession) failCostTelemetry() {
	s.telemetryOnce.Do(func() {
		s.mu.Lock()
		if s.failed == nil {
			s.failed = fmt.Errorf("claude: the $%g spending cap could not be enforced: native cost telemetry stopped during the session", s.capUSD)
		}
		s.mu.Unlock()
		s.stopAtCap()
	})
}

// stopAtCap interrupts the turn, then asks Claude to leave. The stream can
// overshoot between requests; the native estimate is not an invoice.
func (s *interactiveSession) stopAtCap() {
	_, _ = s.proc.Write([]byte{0x03})
	s.requestExit()
}

// sawOutput keeps a bounded tail for readiness and startup-dialog recognition.
// It never answers a dialog: an unrecognised one stops the session.
func (s *interactiveSession) sawOutput(chunk []byte) {
	s.mu.Lock()
	s.terminal = append(s.terminal, chunk...)
	if len(s.terminal) > interactiveTerminalTail {
		s.terminal = append([]byte(nil), s.terminal[len(s.terminal)-interactiveTerminalTail:]...)
	}
	s.lastOutput = time.Now()
	text := harness.StripANSI(string(s.terminal))
	waiting := !s.accepted
	s.mu.Unlock()

	if !waiting {
		return
	}
	if reason := startupDialog(text, s.prompt); reason != "" {
		s.fail(errors.New(reason))
	}
}

var (
	trustDialog = regexp.MustCompile(`(?i)(do you trust the (files|authors|folder)|workspace trust|trust this (folder|directory))`)
	authDialog  = regexp.MustCompile(`(?i)(invalid api key|not logged in|please (log|sign) in|authentication (failed|required)|oauth (token|login)|api key.*(missing|invalid)|no api key)`)
	// Claude Code refuses to start when it inherits another session's markers.
	// The variable's name is matched only as written: its banner renders as
	// "ClaudeCode" once the cursor moves stand in for the space.
	nestDialog  = regexp.MustCompile(`(?i:nested (claude|session)|cannot be launched inside|already inside a claude)|\bCLAUDECODE\b`)
	otherDialog = regexp.MustCompile(`(?mi)(do you want to|press enter to continue|\(y/n\)|\[y/n\]|❯\s*\d+\.|^\s*\d+\.\s+(yes|no)\b|enter to (confirm|select))`)
)

// startupDialog names a startup screen in the terminal tail. A prompt can be
// rendered before it is accepted, so a match that occurs in the work order is
// the session's own prose, not a dialog. Such a match is ignored; a real dialog
// that happens to share a phrase with the prompt fails at the deadline.
func startupDialog(text, prompt string) string {
	prompt = normalizeDialogText(prompt)
	switch {
	case dialogMatch(trustDialog, text, prompt):
		return "claude: Claude Code is waiting at its workspace trust dialog; open the repository with claude once and trust it before running ploopy interactively"
	case dialogMatch(authDialog, text, prompt):
		return "claude: Claude Code reported an authentication failure; sign in with `claude auth login` or fix its configured credentials"
	case dialogMatch(nestDialog, text, prompt):
		return "claude: Claude Code refused to start inside another Claude Code session; unset its inherited nesting markers and start ploopy from a normal shell"
	case dialogMatch(otherDialog, text, prompt):
		return "claude: Claude Code is showing a startup prompt ploopy will not answer for you; clear it with an interactive claude run first"
	default:
		return ""
	}
}

func dialogMatch(pattern *regexp.Regexp, text, prompt string) bool {
	for _, match := range pattern.FindAllString(text, -1) {
		if !strings.Contains(prompt, normalizeDialogText(match)) {
			return true
		}
	}
	return false
}

func normalizeDialogText(text string) string {
	text = strings.TrimSpace(text)
	text = strings.TrimSpace(strings.TrimPrefix(text, "❯"))
	text = strings.Join(strings.Fields(text), " ")
	return strings.ToLower(text)
}

// supervise owns the native lifecycle: it supplies an oversized prompt, starts
// the transcript, and exits only after an accepted prompt's turn ends with no
// background work left.
func (s *interactiveSession) supervise() {
	defer close(s.supervised)
	deadline := time.Now().Add(interactiveStartupTimeout)
	for {
		waitCtx := s.runCtx
		stop := func() {}
		if !s.sessionStarted() {
			var cancel context.CancelFunc
			waitCtx, cancel = context.WithDeadline(s.runCtx, deadline)
			stop = cancel
		}
		hook, ok := s.collector.Next(waitCtx)
		stop()
		if !ok {
			if s.runCtx.Err() != nil {
				return
			}
			if !s.sessionStarted() {
				s.fail(fmt.Errorf("claude: no SessionStart hook arrived within %s; interactive mode needs Claude Code %s or newer with lifecycle hooks", interactiveStartupTimeout, MinClaudeVersion))
			}
			return
		}
		s.observe(hook)
	}
}

func (s *interactiveSession) observe(hook Hook) {
	switch hook.Event {
	case "SessionStart":
		s.markStarted()
		s.startTranscript(hook)
		if s.paste {
			s.wg.Add(1)
			go s.deliverPaste()
		}
	case "Stop":
		s.mu.Lock()
		s.stops++
		accepted := s.accepted
		s.mu.Unlock()
		if !accepted {
			s.fail(errors.New("claude: a Stop arrived before UserPromptSubmit confirmed the prompt; interactive hooks are incomplete"))
			return
		}
		s.retainFinal(hook)
		if outstandingWork(hook) {
			return
		}
		s.requestExit()
	case "StopFailure":
		s.mu.Lock()
		s.stopFailure = &hook
		s.mu.Unlock()
		s.retainFinal(hook)
		s.requestExit()
	case "UserPromptSubmit":
		s.mu.Lock()
		s.accepted = true
		s.mu.Unlock()
	case "SessionEnd":
		s.startFrom(hook)
	}
}

func (s *interactiveSession) sessionStarted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionSeen
}

func (s *interactiveSession) markStarted() {
	s.mu.Lock()
	s.sessionSeen = true
	s.mu.Unlock()
}

func (s *interactiveSession) retainFinal(hook Hook) {
	if tr := s.transcriptReader(); tr != nil {
		tr.Final(hook.LastAssistant)
	}
}

func (s *interactiveSession) startFrom(hook Hook) {
	if hook.TranscriptPath != "" {
		s.startTranscript(hook)
	}
}

func (s *interactiveSession) startTranscript(hook Hook) {
	if hook.TranscriptPath == "" {
		return
	}
	s.transcriptMu.Lock()
	if s.transcript != nil {
		s.transcriptMu.Unlock()
		return
	}
	tr := NewTranscript(TranscriptOptions{Path: hook.TranscriptPath, SessionID: s.id})
	s.transcript = tr
	s.transcriptMu.Unlock()

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		_ = tr.Follow(s.runCtx)
	}()
	go func() {
		defer s.wg.Done()
		for event := range tr.Events() {
			if event.Kind == harness.EventUsage {
				s.noteTranscriptUsage()
			}
			select {
			case s.events <- event:
			case <-s.runCtx.Done():
				return
			}
		}
	}()
}

func (s *interactiveSession) transcriptReader() *Transcript {
	s.transcriptMu.Lock()
	defer s.transcriptMu.Unlock()
	return s.transcript
}

// deliverPaste waits for a ready prompt, then supplies the work order exactly,
// with its newlines and metacharacters intact.
func (s *interactiveSession) deliverPaste() {
	defer s.wg.Done()
	timer := time.NewTimer(interactiveStartupTimeout)
	defer timer.Stop()
	for {
		if s.readyForInput() {
			break
		}
		select {
		case <-s.runCtx.Done():
			return
		case <-timer.C:
			s.fail(errors.New("claude: the interactive terminal never became ready for a large prompt"))
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
	if strings.Contains(s.prompt, "\x1b[201~") {
		s.fail(errors.New("claude: the prompt contains a bracketed-paste terminator"))
		return
	}
	if _, err := s.proc.Write([]byte("\x1b[200~" + s.prompt + "\x1b[201~\r")); err != nil {
		s.fail(fmt.Errorf("claude: could not paste the prompt: %w", err))
	}
}

func (s *interactiveSession) readyForInput() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.sessionSeen || time.Since(s.startedAt) < interactiveReadyMinimum {
		return false
	}
	text := harness.StripANSI(string(s.terminal))
	if strings.Contains(text, "? for shortcuts") || strings.Contains(text, "bypass permissions") ||
		strings.Contains(text, "Bypass permissions") || strings.Contains(text, "accept edits") {
		return true
	}
	last := s.lastOutput
	if last.IsZero() {
		last = s.startedAt
	}
	return time.Since(last) >= interactiveReadyQuiet
}

// requestExit drains the tail of the transcript, then asks Claude to leave. A
// CLI that will not leave is escalated; a turn that already ended still counts.
// Claude Code leaves on a second Ctrl-D, the first only showing "Press Ctrl-D
// again to exit".
func (s *interactiveSession) requestExit() {
	s.exitOnce.Do(func() {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			select {
			case <-time.After(interactiveDrain):
			case <-s.runCtx.Done():
				return
			}
			if _, err := s.proc.Write([]byte{0x04}); err != nil {
				return
			}
			select {
			case <-s.exited:
				return
			case <-s.runCtx.Done():
				return
			case <-time.After(interactiveExitGap):
			}
			if _, err := s.proc.Write([]byte{0x04}); err != nil {
				return
			}
			select {
			case <-s.exited:
			case <-s.runCtx.Done():
			case <-time.After(interactiveExitGrace):
				s.mu.Lock()
				s.forced = true
				s.mu.Unlock()
				s.proc.Kill()
			}
		}()
	})
}

func (s *interactiveSession) fail(err error) {
	s.mu.Lock()
	if s.failed == nil {
		s.failed = err
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *interactiveSession) finish() {
	s.finishedOnce.Do(func() {
		s.outcome.Exit = s.exit
		s.outcome.TimedOut = s.timedOut
		s.outcome.Transport = harness.TransportInteractive

		s.mu.Lock()
		failure := s.failed
		stopFailure := s.stopFailure
		stops := s.stops
		accepted := s.accepted
		started := s.sessionSeen
		forced := s.forced
		before := s.statusBefore
		budget := s.statusBudget
		cost := s.statusCost
		costSeen := s.statusCostSeen
		capped := s.capped
		telemetryNote := s.telemetryNote
		s.mu.Unlock()

		s.outcome.BudgetBefore = before
		s.outcome.Budget = budget
		if costSeen {
			s.outcome.CostUSD = cost
		}

		tr := s.transcriptReader()
		if tr != nil {
			s.outcome.Tokens = tr.Tokens()
			text := tr.Text()
			s.outcome.Marker, s.outcome.Reason = harness.ParseMarker(text)
			if s.outcome.RateLimit == nil {
				s.outcome.RateLimit = harness.RateLimitFromText(text, time.Now())
			}
			s.outcome.Degraded = append(s.outcome.Degraded, tr.Notes()...)
			if id := s.transcriptSession(); id != "" {
				s.outcome.SessionID = id
			}
		}
		if s.outcome.SessionID == "" {
			s.outcome.SessionID = s.id
		}
		s.outcome.Turns = stops

		if stopFailure != nil {
			s.applyFailure(*stopFailure)
		}
		if capped {
			s.outcome.Marker, s.outcome.Reason = harness.None, ""
		}
		if telemetryNote != "" {
			s.outcome.Degraded = append(s.outcome.Degraded, telemetryNote)
		}
		if failure == nil && s.capUSD > 0 && !costSeen && !s.timedOut && s.parent.Err() == nil {
			failure = fmt.Errorf("claude: the $%g spending cap could not be enforced: native cost telemetry was unavailable", s.capUSD)
		}
		if failure == nil && !started && s.parent.Err() == nil && !s.timedOut {
			s.outcome.Degraded = append(s.outcome.Degraded, "Claude never reported SessionStart: interactive lifecycle hooks were not observed")
		}
		if failure == nil && started && !accepted && s.parent.Err() == nil && !s.timedOut {
			s.outcome.Degraded = append(s.outcome.Degraded, "Claude never confirmed the prompt with UserPromptSubmit")
		}
		if forced {
			s.outcome.Degraded = append(s.outcome.Degraded, "Claude did not exit after its turn; the process was terminated")
		}
		s.outcome.Degraded = append(s.outcome.Degraded, s.collector.Notes()...)
		if failure == nil && started && s.outcome.Marker != harness.None && s.outcome.Tokens == (harness.Tokens{}) {
			s.outcome.Degraded = append(s.outcome.Degraded, "the transcript reported no token usage")
		}
		if failure == nil && started && !costSeen {
			s.outcome.Degraded = append(s.outcome.Degraded, "interactive mode did not report cost, so the spend is unknown")
		}
		if failure != nil && s.parent.Err() == nil {
			s.err = failure
		}
	})
}

func (s *interactiveSession) transcriptSession() string {
	for _, hook := range s.collector.Accepted() {
		if hook.Event == "SessionStart" && hook.SessionID != "" {
			return hook.SessionID
		}
	}
	return ""
}

func (s *interactiveSession) applyFailure(hook Hook) {
	text := strings.TrimSpace(strings.Join([]string{hook.Error, hook.LastAssistant}, " "))
	lower := strings.ToLower(text)
	limit := strings.Contains(lower, "rate_limit") || strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "usage limit") || strings.Contains(lower, "429")
	if !limit {
		s.outcome.Degraded = append(s.outcome.Degraded, "Claude reported StopFailure: "+firstLine(text))
		return
	}
	s.outcome.RateLimit = harness.RateLimitFromText(hook.LastAssistant, time.Now())
	if s.outcome.RateLimit == nil {
		s.outcome.RateLimit = &harness.RateLimit{Reason: firstLine(text)}
	}
	s.outcome.Marker, s.outcome.Reason = harness.None, ""
}

func outstandingWork(hook Hook) bool {
	for _, task := range hook.BackgroundTasks {
		switch strings.ToLower(strings.TrimSpace(task.Status)) {
		case "completed", "complete", "done", "success", "failed", "error", "stopped", "cancelled", "canceled":
		default:
			return true
		}
	}
	return false
}
