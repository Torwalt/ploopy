---
test: yes
context: docs/plans/CLAUDE_INTERACTIVE.md
---

# Fixes from the review of CLAUDE_INTERACTIVE

Status: active task document, written 2026-11-26 against `cbaf972` by the triage
of `docs/plans/CLAUDE_INTERACTIVE_REVIEW.md`.

Each unit fixes a defect a review found and the triage confirmed. Any design
decisions below are the triage's recommendations. This plan implements them as
written unless the author revises the plan before running it.

## Recommended design decisions

### D1 — A startup-dialog match never comes from the work order's own text

**Choice:** `startupDialog` keeps its patterns and keeps scanning the terminal
tail until `UserPromptSubmit` is accepted, but a match counts only when the
matched text — trimmed of surrounding whitespace and a leading `❯` selection
marker, compared case-insensitively with runs of whitespace collapsed — does not
occur in the session's prompt. A match that does occur in the prompt is ignored;
a real dialog that happens to share a phrase with the prompt is then still never
answered and fails through the existing startup deadline.

**Why:** the TUI can render the prompt (positional or pasted) before
`UserPromptSubmit` reaches the collector, so the tail being scanned contains
arbitrary work-order prose such as "Do you want to" or "(y/n)". Ending the scan
at a readiness footer does not help, because a positional prompt can arrive in
the same frame as the footer; ending it at `SessionStart` relies on an
unverified ordering of every startup screen. Excluding the prompt's own text is
independent of timing and layout, and it keeps the plan's rule that unknown
dialogs are never answered.

### D2 — `Spec.Extra` refuses short-option clusters and attached short values

**Choice:** `validateInteractive` refuses every `Spec.Extra` token that starts
with a single `-`, is longer than two characters and does not start with `--`
(for example `-pc`, `-r<uuid>`, `-w<name>`, `-dapi`). The error names the token
and asks for separate short options or the long `--name=value` form. Existing
checks of `-x`, `--name` and `--name=value` stay as they are.

**Why:** the work order requires failing clearly rather than launching another
mode, and the installed CLI expands `-pc` to `-p -c` and `-r<id>` to
`--resume <id>`. Parsing clusters correctly needs a maintained table of which
short options take values, and refusing only clusters that contain `p`, `c`,
`r` or `w` misreads attached values such as `-dapi`. Refusing the whole form is
the smallest rule that cannot launch another mode; every refused spelling has a
long equivalent.

### D3 — With a cap, cost telemetry that stops during work stops the session

**Choice:** while `Spec.MaxBudgetUSD` is set and a first cost sample has been
seen, the session treats cost telemetry as failed when either:

- a statusline observation arrives without a cost, or cannot be decoded; or
- the transcript reports usage for an assistant message, and no cost sample
  arrives within `interactiveCostLag` (a named variable tests can shorten,
  30 s by default) after that usage was observed.

On failure the session stops the way it does at the cap (interrupt, then the
bounded exit) and `Wait` returns an explicit error naming the cap and that
native cost telemetry stopped during the session. It does not set
`Outcome.Exhausted`. The existing error for a cap with no cost sample at all
stays.

**Why:** the plan requires "stop with an explicit error if required cost
telemetry fails during work" and "never silently drop a cap". A pure time-based
liveness check would stop sessions during long tool runs, which produce no new
requests and so no status refresh; tying the deadline to new transcript usage
only fires when spend happened without a matching cost observation. A
finish-time check alone would let the session keep spending past the cap.
The 30 s lag is generous against the status line's sub-second refresh and the
2 s bound on a user status command; it is a provisional value.

Every unit:

- first shows the defect with a test that fails, where a test can show it, then
  fixes it and keeps the test;
- makes the smallest change that fixes the defect, in the code the unit names;
- implements cited recommended decisions as written and never makes another
  design decision itself; when the fix turns out to need one the plan does not
  make, it finishes BLOCKED and names the decision.

## Stage 1 — Fixes

### 1.1 Close the transcript's events on every return and keep a dropped record bounded

**Goal:** `Transcript.Follow` must close `Events()` on every return, as the
`Events` comment promises, and must hold at most `transcriptMaxRecord` bytes of
a record it is dropping.

**Evidence:** `internal/harness/claude/transcript.go:178-181` — with a blank
`Path` (for example `"   "`), `Follow` returns `claude transcript: no path`
before `defer close(t.events)`; `Events()` stays open, so the forwarding
goroutine in `interactive.go:526` that ranges over it never ends and `reap`'s
`s.wg.Wait()` (`interactive.go:288`) hangs. `startTranscript` rejects only the
empty string (`interactive.go:507`). Should: the channel is closed when
`Follow` returns, whatever it returns.
`internal/harness/claude/transcript.go:232-243` — after the first overflow sets
`dropping`, every later read is still appended to `pending` and the cap check is
skipped, so a record with no newline grows `pending` without bound until its
newline arrives. Should: bytes of a dropped record are discarded as they arrive,
so `pending` never exceeds the cap; the record is still dropped once and noted
once, and the record after its newline is decoded normally.

**Start from:** `Transcript.Follow` in `internal/harness/claude/transcript.go`.

**Done when:** a test calling `Follow` on `Path: "   "` sees `Events()` closed
when `Follow` returns; a test that writes more than `transcriptMaxRecord` bytes
of one record over several reads (shorten the bound through a variable if the
constant must become one) shows `pending` stays at or below the bound, the
record is dropped with one note, and a following record is decoded; both fail
before the change. `go test ./internal/harness/claude` is green.

### 1.2 Release an in-flight PTY write when the terminal is closed

**Goal:** `PTY.Close` documents that it releases an in-flight `Write`, but a
`Write` blocked because the child does not read its terminal stays blocked, so a
cancelled or timed-out interactive session with a pasted prompt never finishes
`Wait`. Make `Close` release a blocked `Write` (and keep releasing a blocked
`Read`).

**Evidence:** `internal/harness/pty.go:150-154` (`Write` is a plain write on the
master) and `:235-249` (`Close` claims to release it);
`internal/harness/claude/interactive.go:565` (`deliverPaste` writes a prompt
over 64 KiB in one `Write`), `:451` (it is tracked by `s.wg`) and `:288`
(`reap` waits on `s.wg` after `s.proc.Close()`). A review reproduced it: a
~176 KiB prompt, a fake `claude` that never reads stdin, a cancelled context —
`deliverPaste` stayed in `syscall.Write` and `reap` in `WaitGroup.Wait` past
40 s. Should: cancellation and timeout reap the session even when the terminal
input is backpressured (plan: "Bounded buffers must not cause a deadlock if
cancellation arrives while output is backpressured").

**Start from:** `StartPTY`, `Write` and `Close` in `internal/harness/pty.go`.
The master file is in blocking mode, so closing it does not interrupt a write
in progress; one way is to keep the master non-blocking under Go's runtime
poller (for example by not calling `File.Fd()` on it and using `SyscallConn`
where a raw descriptor is needed), so `Close` makes a blocked `Read` or `Write`
return an error. Keep `Resize`, the raw log and the existing PTY tests working.

**Done when:** a test in `internal/harness` starts a child that never reads
stdin, has a goroutine `Write` more than the terminal buffer holds, then calls
`Close`, and sees the `Write` return within a few seconds; an interactive test
in `internal/harness/claude` with a prompt over `maxPromptArgument` and a fake
that never reads stdin cancels its context and sees `Wait` return promptly.
Both fail before the change. `go test ./internal/harness/...` is green.

### 1.3 Ignore startup-dialog matches that are the work order's own text

**Goal:** implement D1, so a work order containing a dialog-like phrase is not
refused as a startup prompt.

**Evidence:** `internal/harness/claude/interactive.go:373-390` — `sawOutput`
runs `startupDialog` (`:400-413`) over the whole terminal tail while the prompt
is not yet accepted; the patterns at `:392-398` match ordinary prose ("Do you
want to", "(y/n)", "press enter to continue", "trust this folder", "not logged
in", "CLAUDECODE"). When the TUI renders the prompt before `UserPromptSubmit`
is processed (`:473-475`), the session fails with "will not answer" and is
killed. A review reproduced it with a fake that echoes the bracketed paste
before forwarding `UserPromptSubmit`. Should: per D1, a match that occurs in
the prompt is ignored.

**Start from:** `sawOutput` and `startupDialog` in
`internal/harness/claude/interactive.go`; the prompt is the session's `prompt`
field for both positional and pasted delivery.

**Done when:** an interactive test whose fake echoes a prompt containing "Do you
want to continue? (y/n)" and "trust this folder" to the terminal before
forwarding `UserPromptSubmit` lands normally (fails before the change, passes
after), and with the pasted path as well as the positional one;
`TestInteractiveTrustDialogIsNotAccepted`, `TestInteractiveAuthFailureIsReported`
and `TestInteractiveUnknownDialogIsNotAnswered` stay green.
`go test ./internal/harness/claude` is green.

### 1.4 Refuse short-option clusters and attached short values in `Spec.Extra`

**Goal:** implement D2, so `-pc`, `-cp`, `-r<uuid>` or `-w<name>` in the harness
arguments cannot start print mode, resume a session or create a worktree.

**Evidence:** `internal/harness/claude/interactive.go:150-169` —
`validateInteractive` strips only `=…` from each token and matches the result
against exact names, so `-pc` and `-r<uuid>` match nothing and pass;
`interactiveArgv` (`:188`) appends them. The installed 2.1.287 CLI parses
`-rnosuchsession-xyz` as `--resume nosuchsession-xyz` and accepts `-pc` as
`-p -c`. Should: per D2, these tokens are refused before launch with an error
naming them.

**Start from:** `validateInteractive` in
`internal/harness/claude/interactive.go`.

**Done when:** `TestInteractiveRejectsPrintAndConflictingFlags` (or a sibling
test) also refuses `-pc`, `-cp`, `-r0d3c…` and `-wname`, and still accepts the
spellings it accepted before that are not single-dash tokens longer than two
characters; the new cases fail before the change.
`go test ./internal/harness/claude` is green.

### 1.5 Stop a capped session whose cost telemetry stops during work

**Goal:** implement D3, so a requested cap is never left silently unenforced
after a first cost sample.

**Evidence:** `internal/harness/claude/interactive.go:322-344` — `applyStatus`
records a cost only when one is present and keeps no time for it; a later
observation without cost is accepted silently. `:679-680` — `finish` fails only
when no cost was ever seen. `cmd/ploopy/statusline.go:29-34` — the wrapper
prints a forwarding failure and exits 0, so the adapter cannot see it. With a
cap, one below-cap sample followed by window-only samples leaves
`Outcome.Exhausted` empty and `Wait` error-free while the session keeps
spending. Should: per D3, the session stops with an explicit error.

**Start from:** `applyStatus`, the transcript event forwarding in
`startTranscript` (`interactive.go:506-534`, where transcript usage events pass
through) and `finish` in `internal/harness/claude/interactive.go`; the fake
statusline in `internal/harness/claude/interactive_test.go` (`fakeStatus`).

**Done when:** interactive tests with `MaxBudgetUSD` set cover (a) one below-cap
cost sample followed by a status sample without cost, and (b) one below-cap cost
sample followed by a transcript assistant record with usage and no further
cost sample within a shortened `interactiveCostLag`; in both `Wait` returns an
error mentioning the cap and cost telemetry, `Outcome.Exhausted` is empty, and
the process is stopped. Both fail before the change. A capped session whose
cost samples keep arriving, and an uncapped session that loses cost, behave as
before. `go test ./internal/harness/claude` is green.

### 1.6 Refuse a cap when a managed drop-in sets the status line

**Goal:** `managedStatusline` must also find a `statusLine` set in the managed
drop-in directory, so a requested cap is refused before launch there as it is
for `managed-settings.json`.

**Evidence:** `internal/harness/claude/statusline.go:202-228` — only one file is
read (the `CLAUDE_CODE_MANAGED_SETTINGS_PATH` path, else the platform's
`managed-settings.json`). The installed 2.1.287 CLI also merges
`managed-settings.d/*.json` from the managed settings directory into the policy
tier, which outranks `--settings`. A `statusLine` there wins over ploopy's
wrapper, so `interactiveStatusline` (`interactive.go:118-128`) accepts the cap,
the session starts and spends, and fails only at `finish` with "cost telemetry
was unavailable". Plan: "With a requested cap, reject unsupported capability
combinations before work starts."

**Start from:** `managedStatusline` and `managedStatuslinePaths` in
`internal/harness/claude/statusline.go`. Read every `*.json` in the
`managed-settings.d` directory beside the managed file the adapter already
reads, in name order; any command status line there counts as managed. An
unreadable drop-in follows the existing unreadable-settings path. A missing
directory is not an error.

**Done when:** a test with an empty or absent `managed-settings.json` and a
`managed-settings.d/10-status.json` setting a command `statusLine` makes a
capped `Start` fail before launch with the managed-status-line error, and an
uncapped one report the managed note; it fails before the change.
`TestInteractiveManagedStatuslineRejectsACap` and
`TestStatuslineCapabilityRejectsAManagedStatusline` stay green.
`go test ./internal/harness/claude` is green.

### 1.7 Name the transport when a plan unit runs Claude

**Goal:** the run line must name the Claude transport whenever the run can start
a Claude session, including a unit that names `Agent: claude` for itself, such
as a review plan's triage or direct-review unit.

**Evidence:** `cmd/ploopy/run.go:631-644` — `transportSuffix`/`chosenUsesClaude`
consider only the primary, secondary and rescue agents; `run.go:379-386` adds
only a lent Claude subscription. `ploopy review` on a plan with
`agent: opencode` and a Claude triage prints no `, claude interactive`, though
the triage unit (`internal/review/review.go:298-300`, run through
`internal/loop/loop.go:597-608` `unitAgent`) uses the shared Claude adapter.
Plan: "Make the mode visible even with Claude only in an auxiliary role";
"Run output identifies the selected transport".

**Start from:** `runOnce`'s run line and `chosenUsesClaude` in
`cmd/ploopy/run.go`; a unit's own agent is `u.Fields["Agent"]` on the plan's
units.

**Done when:** a test running (or building the run line for) a plan whose
primary is `opencode` and one of whose units names `Agent: claude` sees
`, claude print` or `, claude interactive` in the run line (fails before the
change); a plan with no Claude in any role still prints no transport.
`go test ./cmd/ploopy` is green.

### 1.8 Keep the recorded windows when importing an interactive Claude session

**Goal:** `ploopy history --import` must not read an interactive session's raw
terminal log as stream-json and drop the usage window its stats record holds.

**Evidence:** `cmd/ploopy/history.go:142-144` — every Claude record's `Before`
and `After` are replaced by `transcriptBudgets` of `<stem>.log`;
`history.go:170-184` returns whatever `claude.LogBudgets` found. An interactive
session's `.log` is raw PTY output (`internal/harness/claude/interactive.go:76`),
so `LogBudgets` finds no `rate_limit_event` and returns `(nil, nil)`, and the
stats record's `Budget` set as `After` at `history.go:139` is overwritten with
nil. Should: an interactive record keeps `After: rec.Budget`; its `Before`
stays unknown (nil), since the stats record holds no before sample. Print
records are read from their log as today.

**Start from:** `importHistory` and `transcriptBudgets` in
`cmd/ploopy/history.go`; the record's `Transport` is
`harness.TransportInteractive` for these sessions.

**Done when:** an import test with a Claude stats session whose `Transport` is
interactive, whose `Budget` is set and whose `logs/<stem>.log` holds ANSI bytes
sees the imported record's `After` equal that budget and `Before` nil (fails
before the change); `TestTheHistoryImportsWhatTheCheckoutsHold` stays green.
`go test ./cmd/ploopy` is green.
