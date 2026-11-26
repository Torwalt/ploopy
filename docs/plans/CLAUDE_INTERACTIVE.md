---
agent: opencode
model: opencode-go/deepseek-v4.1-flash
effort: high
test: yes
subscriptions: none
---

# Interactive Claude Code sessions

Status: active task document, written 2026-11-26 against `e41dc67`.

## Decisions settled with the author (2026-11-26)

- Deliver a complete, supported optional feature, not an A/B prototype.
- A flag selects genuine interactive Claude Code sessions instead of `claude -p`.
  Keep the existing print transport available so the author can compare them.
- Execute this plan with OpenCode Go DeepSeek, using the exact model in the
  front matter. No paid Claude session is required for implementation or checks.
- A slower depletion of the five-hour allowance is the motivation, not a
  promised result or a completion gate. The author can measure it afterwards.

## Implementation contract

The details below are implementation choices for this pass, not additional
claims about what the author specified. Every executor receives this preamble.

### Selection and scope

- Use `--claude-interactive[=false]` on commands that start sessions (`run`,
  `review`, and `land`), with `[agents.claude] interactive = true|false` as the
  repository default. An explicit flag wins over the file; absent both, print
  mode remains the default. Do not infer a transport from model or auth state.
- Offer the same choice in interactive selection. Make it available when Claude
  can be used in any role, including a secondary, rescue, triage, lending route,
  or landing repair. The resolved choice applies to every Claude session in
  that invocation, including chained review/fix plans and later role changes.
- This is a startup setting. Do not add live transport switching to `adjust`,
  plan front matter, or remembered last-run defaults. Show the effective mode
  in the board/run description; preserve it explicitly across detached launch.
  An explicit false must survive a repository default of true.
- Keep the harness identity `claude`, existing model/effort choices, subscription
  leases and routing. Transport is not another provider or subscription. Apply
  the choice in command/adapter construction; the loop never branches on Claude
  or its mode. Do not mutate a running session's transport.

### Process and lifecycle

- Implement a native Go PTY transport. No Python/Node service, tmux server,
  terminal emulator dependency, or SDK runtime is required by this feature.
  Ploopy's existing detached tmux launch remains independent of this PTY.
- Run the installed, unmodified `claude` CLI interactively, without `-p`,
  `--input-format`, or `--output-format`. Use a new session UUID for each unit
  unless `Spec.SessionID` supplies one. Preserve model, effort, title, deny
  rules, repository cwd, timeout, and the existing git guard.
- Supply the work order reliably, preserving multiline text, Unicode and shell
  metacharacters. Never interpolate a prompt into a shell command. Prefer an
  initial prompt argument when within platform argument-size limits; support
  large work orders through bracketed paste after readiness. A submit hook
  must confirm acceptance before interpreting any completion for that prompt.
- Observe native hooks and the JSONL transcript, not rendered screen text for
  agent content or verdicts. Obtain the transcript path from hook data, rather
  than recreating Claude's cwd-path encoding. Bounded terminal recognition may
  handle readiness and known startup screens. Never blindly send Enter through
  unknown dialogs or silently consent to trust/auth/permission changes.
- Claude owns tools, permissions, context, compaction, auth and retries. Keep
  the current explicit unattended permission policy and PreToolUse git guard.
  Do not set a false entrypoint, impersonate another client, patch Claude,
  remove environment markers to disguise orchestration, or call a provider.
  If inherited nesting state prevents startup, give an actionable error.
- A Stop hook means a turn ended, not that git says the unit landed. Separate
  it from process exit, tool completion and SubagentStop. Handle StopFailure,
  SessionEnd, startup failure, and the absence of expected hook capabilities.
  Do not end a turn while its native lifecycle reports outstanding background
  work that can resume it. No idle screen heuristic may declare success.
- A final message can reach Stop before it is flushed to the transcript.
  Retain the hook's final-message field, drain pending transcript records,
  deduplicate overlapping observations, then request graceful exit. Account
  separately for a completed turn and a process killed during shutdown.
- Cancellation and timeout terminate Claude and its descendants and close all
  PTY/IPC/readers. Reap the process exactly once; bound graceful shutdown and
  escalate when necessary. Preserve the existing completed-versus-interrupted
  session contract, including work committed just before cancellation.
- Private per-session IPC and temporary files must be isolated between parallel
  plans/worktrees, survive no longer than needed, and never enter git. Hook
  endpoints accept only their own session's events. Bounded buffers must not
  cause a deadlock if cancellation arrives while output is backpressured.

### Events, accounting, caps and logs

- Satisfy the existing `Harness`/`Session`/`Event`/`Outcome` contract. Keep native
  transcript parsing separate from print stream-json framing. Share genuinely
  common decoding without redesigning the working print adapter.
- Emit text, tool start/end, usage and budget observations through existing
  events. Deduplicate transcript blocks by native request/message/tool identity;
  repeated usage is not an increment. Compaction or subagent records must not
  count old history twice. Include observed subagent usage once; do not add it
  again to a native total already including it. Missing data stays unknown and
  produces an accurate degradation note, never fabricated zero consumption.
- Capture structured statusline input for native cost estimates and subscription
  windows where the installed CLI supports it. Preserve a user's statusline
  behavior by safely composing the collector, or leave the user configuration
  intact and report the unavailable measurement. Never rewrite user settings.
  Keep before/after snapshots honest: the first post-request sample is not a
  pre-request baseline. Do not make extra model requests just to read usage.
- Detect subscription rejection/reset information from native failure events,
  transcript and statusline observations as available. Feed existing rate-limit
  wait/routing behavior. Do not turn a usage limit into BLOCKED or burn retries.
  Missing an exact reset time follows the existing unknown-reset policy.
- `--max-budget-usd` is a print-only CLI option. Interactive mode must preserve
  `Spec.MaxBudgetUSD` through adapter-side monitoring of native session cost,
  including subagents, and stop with `Outcome.Exhausted` at the cap. Document
  asynchronous overshoot; do not call the estimate a subscription invoice.
  With a requested cap, reject unsupported capability combinations before work
  starts; stop with an explicit error if required cost telemetry fails during
  work. Never silently drop a cap or substitute a made-up token price table.
- The print adapter's `warmer` uses stream control requests. Do not write them
  into the PTY or send conversational cache pings. Interactive mode leaves cache
  policy to native Claude; announce that `[agents.claude] cache` applies only to
  print mode. Print warming behavior remains unchanged.
- Preserve a durable structured session log for replay/diagnosis and a distinct
  raw PTY log for startup/terminal failures. Do not mix ANSI bytes into JSONL or
  overwrite Claude's transcript. Logs remain usable after temporary IPC cleanup.
- Add an optional generic session `transport` field, with `print` or
  `interactive` for Claude, to outcome, stats and history where needed to make
  later comparisons possible. Old records remain readable and other harnesses
  omit it. This is descriptive metadata: the judge never uses it. Keep the
  frozen state format unchanged unless a demonstrated consumer requires an
  additive omitted-when-empty field. Do not build an A/B benchmark or dashboard.

### Compatibility and verification

- The checkout currently supplies Claude Code 2.1.287. Current online documents
  may describe newer hooks/fields; check local `claude --help` and supported
  behavior without submitting inference. State the tested minimum version and
  detect missing required capabilities. Never silently fall back to print mode.
- Native PTY behavior must support the repository's Linux and Darwin targets.
  A small maintained Go PTY dependency is acceptable; update `go.mod`, `go.sum`
  and the Nix vendor hash together if introduced. Do not hand-roll a broad
  terminal library or refactor unrelated process execution.
- Automated tests use a scripted executable named `claude` on PATH, temporary
  transcript/IPC files, and real PTYs where needed. No login, network, subscription
  allowance, tmux session or live-model result is a test dependency. Skip only
  explicitly unsupported host environments with a clear reason.
- Reference patterns, not dependencies: Finndersen/claude-interactive-sdk
  (`_tmux.py`, `_client.py`, `_stream.py`) and obra/claude-session-driver show
  interactive input, Stop hooks and transcript observation. Their capabilities
  and billing claims are not evidence that our adapter works. User experiments
  in anthropics/claude-code#97074 and pingdotgg/t3code#24649 motivate the option;
  no numerical saving is part of the product contract.
- Required final checks: `go build -o /dev/null ./...`, `go vet ./...`,
  `test -z "$(gofmt -l .)"`, `go test ./...`, and `nix flake check`.
  Live subscription measurements are an optional author activity after landing.

## Stage 1 — Native process and observation

### 1.1 Own an interactive child through a PTY

**Goal:** Add a focused PTY process primitive under `internal/harness`, ready for
the Claude adapter without changing the default adapter path.

**Start from:** `internal/harness/proc.go`, `internal/harness/harness.go`,
`go.mod`, `flake.nix`. Preserve the existing pipe process API. Implement explicit
PTY size/TERM, controlling terminal and process ownership for Linux/Darwin,
input writes, raw-byte draining, context/timeout handling, graceful shutdown and
whole-tree termination. A dedicated native-process session may be more suitable
than forcing TUI bytes through the existing line-oriented `Proc`.

**Done when:** Real PTY fixture tests verify isatty on stdin/stdout/stderr,
multiline/Unicode I/O, prompt data not being interpreted by a shell, cancellation,
timeout, a descendant that outlives its parent, and cleanup without blocked
readers or unreaped children. Existing print process tests still pass. Any new
dependency and Nix vendor hash are updated in this commit.

### 1.2 Collect isolated native lifecycle hooks

**Goal:** Add session-scoped hook collection for interactive Claude lifecycle
events, preserving the existing guard and any repository hooks.

**Start from:** `internal/harness/claude/claude.go` (`hookSettings`),
`cmd/ploopy/main.go` and `cmd/ploopy/guard.go`. Add only a narrow native hook
receiver/forwarder if a binary subcommand is needed; it relays observations and
does not execute tool calls. Establish private IPC before starting the child,
validate session identity and persist observations safely. Handle SessionStart,
UserPromptSubmit, Stop, StopFailure, SessionEnd and the background-work metadata
available in the supported CLI. Pin the supported capabilities in fixtures.

**Done when:** Fixture tests cover merged settings with the git guard intact,
different concurrent session IDs, wrong-session input, malformed/duplicate
events, endpoint shutdown, early child exit, and Stop arriving before transcript
flush. Unsupported hook versions yield a clear diagnostic. No inference runs.

### 1.3 Decode native transcripts into session events

**Goal:** Add an incremental transcript reader and decoder for interactive
sessions with accurate text, tool and token observations.

**Start from:** `internal/harness/claude/claude.go` (`streamLine`, `session.read`,
`session.result`), `internal/harness/claude/claude_test.go` and the session
contract in `internal/harness/harness.go`. Resolve the transcript path from
hooks; tolerate creation after startup and incomplete trailing JSONL records.
Use synthetic fixtures modelled on supported native records. Preserve final
message fallback and durable structured logs as specified in the preamble.

**Done when:** Tests cover delayed file creation, split/large records, repeated
message usage, tool start/results, subagents, compaction, malformed/unknown
records, pending final writes and cancellation during tailing. Replayed data
does not duplicate text or totals. Pipe-based stream-json tests remain green.

## Stage 2 — Complete adapter behavior

### 2.1 Run one full interactive Claude session

**Goal:** Integrate the PTY, lifecycle collector and transcript decoder behind
an adapter-level interactive option, initially accessible to tests/programmatic
construction while print stays the production default.

**Start from:** `internal/harness/claude/claude.go` (`Harness.Start`, `session`,
`hookSettings`), the PTY primitive and native collector/decoder added under
`internal/harness`. Build interactive argv with supported model/effort/title,
session identity, permission mode and disallowed tools. Validate `Spec.Extra`
against print-only flags and conflicting mode/session settings, including
`--flag=value` and aliases. Fail clearly rather than launching another mode.
Implement initial-prompt and large-paste delivery, submission acknowledgement,
bounded startup handling, turn completion, background-work waiting and exit.
Keep print cache warming out of this transport.

**Done when:** PATH-injected fake-Claude tests prove there is a real interactive
TTY and no print/stream-format argument; exercise large/multiline prompts,
startup dialogs, auth failure, final-marker fallback, background completion,
tool activity, normal graceful exit, shutdown escalation and cancellation.
Unknown dialogs cannot trigger unintended acceptance. Existing print tests pass.

### 2.2 Preserve usage windows, rate limits and spending caps

**Goal:** Make the interactive adapter obey the same externally meaningful
budget and limit behavior as the current adapter.

**Start from:** `internal/harness/claude/claude.go` (`rateLimitInfo`, budget
decoding and `session.Wait`), `internal/harness/claude/warm.go`,
`internal/harness/budget.go` and the interactive session implementation. Add
native statusline telemetry collection/composition, cost-cap enforcement and
failure mapping. Keep actual token counts, native estimated dollars and
subscription-window percentages distinct. Required telemetry failure must be
observable and must never disable a requested cap.

**Done when:** Tests cover window snapshots with and without an initial sample,
exact and unknown reset times, limit rejection versus a successful final turn,
cap crossing with subagent cost, cap capability rejection, lost/malformed cost
telemetry, an existing user statusline and a hung user statusline command.
Interactive sessions send no warming control request or extra inference prompt;
print warming tests remain unchanged and green.

## Stage 3 — Selection and durable records

### 3.1 Wire the flag and repository default through every session role

**Goal:** Expose the complete adapter through `--claude-interactive` and
`[agents.claude] interactive`, including detached and chained invocations.

**Start from:** `internal/config/config.go` (`Agent`), `cmd/ploopy/main.go`
(`allHarnesses`), `cmd/ploopy/run.go`, `cmd/ploopy/settings.go`,
`cmd/ploopy/review.go`, `cmd/ploopy/triage.go`, `cmd/ploopy/land.go`,
`cmd/ploopy/launch.go` (`chosenFlags`, `launchArgs`) and
`cmd/ploopy/steer.go`. Resolve the startup choice before creating session
agents, carry it through worktree/config reloads and detached arguments, and
retain it for all Claude roles even when the primary harness is OpenCode.
Reject the repository key on non-Claude agents. Do not add adapter names to
the loop or a new transport preference in last-run storage.

**Done when:** Command/config tests cover absent values, true/false, explicit
false overriding a true file value, primary non-Claude with Claude secondary,
rescue/triage/lending/repair selection, follow-up inheritance, and detached
argument reconstruction. Print remains the default. `--help` describes the flag
on all session-starting commands, and non-session commands need no transport.

### 3.2 Offer the transport in interactive selection

**Goal:** Make the feature discoverable through ploopy's primary interactive
interface and keep the resolved choice visible.

**Start from:** `cmd/ploopy/board.go`, `cmd/ploopy/settings.go` (`given`),
`cmd/ploopy/review.go`, `cmd/ploopy/land.go` (`chooseLander`), and
`internal/ui`. Add a print/interactive selection with honest flag/file/default
provenance; an explicit flag locks the choice while a file value prefills it.
Make the mode visible even with Claude only in an auxiliary role, and use the
same choice for the selected invocation. Keep startup-only behavior distinct
from what `adjust` can change.

**Done when:** Board/selection tests cover Claude primary, Claude auxiliary,
switching roles, repository prefills, locked true and false flags, standalone
landing selection, and a mode surviving board-to-detached launch. Run output
identifies the selected transport without claiming a budget saving. No package
outside `internal/ui` gains a new terminal renderer.

### 3.3 Record the transport without changing judgement

**Goal:** Make sessions distinguishable in existing durable observations so the
author can compare real runs later.

**Start from:** `internal/harness/harness.go` (`Outcome`),
`internal/stats/stats.go` (`Record`), `internal/history/history.go` (`Record`),
`internal/loop` record construction, and the report/history/replay readers under
`cmd/ploopy` and `internal/ui`. Add omitted-when-empty generic transport metadata,
populate it in both Claude paths and carry it through ordinary and auxiliary
session recording. Preserve logs, degradation notes and usage snapshots. Display
the transport where sessions are identified, without inventing a new agent name
or changing existing estimation/grouping policy in this pass.

**Done when:** Round-trip and report/history tests cover old records, both Claude
transports and another harness with no field. Tests prove records retain mode
on interruption/limit outcomes. Existing git-based verdicts and frozen state
serialization remain unchanged; no reporting path equates dollar estimates with
five-hour usage percentages.

## Stage 4 — End-to-end coverage and handoff

### 4.1 Exercise supervision through a fake interactive CLI

**Goal:** Verify the full feature across process, adapter and supervisor using
deterministic fake sessions and real temporary git repositories.

**Start from:** `internal/harness/claude/claude_test.go`,
`internal/harness/fake/fake.go`, existing `internal/loop` tests,
`cmd/ploopy/launch_test.go`, `dev/fakeagent` and `dev/sandbox`. Extend the manual
fake-agent path to exercise the interactive transport without making tests
depend on the sandbox. Keep fixture protocol generation consistent with the
new native hook/transcript contracts.

**Done when:** Integration tests cover a committed clean unit landing, a false
DONE without a commit failing judgement, usage-limit rerouting/waiting without
an attempt charge, a completed turn at cancellation being judged, a cut-off
turn being recorded as interrupted, timeout and telemetry failure. Two
simultaneous sessions cannot cross-read logs/hooks or kill each other's trees.
The same suite runs without installed Claude credentials or tmux. Run focused
race tests for the new lifecycle/reader code and the full Go verification set.

### 4.2 Document the supported feature and verify packaging

**Goal:** Finish the production feature with durable documentation, shipped
skill updates and reproducible packaging.

**Start from:** `README.md`, `skills/ploopy/SKILL.md`,
`skills/plan-unit/SKILL.md`, `skills/land-repair/SKILL.md`, `flake.nix`, and
`dev/sandbox`. Update only skills whose actual session/command contract changes.
Document interactive selection, flag true/false, the repository default, scope
across Claude roles, supported CLI versions, startup diagnostics, cap semantics,
cache behavior, logs and mode-tagged history. Include optional manual comparison
instructions using equal models/effort/tasks and isolated account activity;
measure weekly and five-hour changes separately. No benchmark gate or promised
multiplier. Move durable knowledge into these documents and retain this plan.

**Done when:** Help/docs examples agree with tested command behavior; the fake
interactive sandbox path is documented; `go build -o /dev/null ./...`,
`go vet ./...`, `test -z "$(gofmt -l .)"`, `go test ./...` and
`nix flake check` pass. No live Claude session or subscription budget is needed
to complete the plan, and neither the plan nor its eventual state file is deleted.
