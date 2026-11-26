# Optional follow-ups from the review of CLAUDE_INTERACTIVE

Reviewed plan: `docs/plans/CLAUDE_INTERACTIVE.md` (interactive Claude Code
sessions behind `--claude-interactive` / `[agents.claude] interactive`).
Review pass: `docs/plans/CLAUDE_INTERACTIVE_REVIEW.md`, reviewed revision
`06b7488af4edb21426ad4dd466c1691ac37da21d`, triaged 2026-11-26.

Each item below is a useful improvement the landed work is acceptable without.
None is a defect, regression or unmet plan requirement; the required fixes went
to `docs/plans/CLAUDE_INTERACTIVE_FIXES.md`. The items are unordered and
unprioritised.

## Behaviour

### Refuse hook-disabling modes up front

`internal/harness/claude/interactive.go:150-169` (`validateInteractive`) accepts
`--bare` and `--safe-mode` in `Spec.Extra`. Both disable hooks in Claude Code
2.1.287, so the lifecycle hooks never arrive and the session fails after the
30 s startup deadline (`interactive.go:436`) with a message blaming the CLI
version. Proposed: refuse these flags with an actionable error before launch.
Optional because the session still fails rather than silently falling back to
another mode; only the diagnostic is late and misleading.

### Use the statusline's observed reset for a time-less limit failure

`internal/harness/claude/interactive.go:713-726` (`applyFailure`) derives the
limit only from `hook.LastAssistant` prose. When that text has no time but a
statusline sample already carried `rate_limits.five_hour.resets_at` (held in
`s.statusBudget`, decoded at `statusline.go:100-121`), the exact reset is
discarded and the unknown-reset policy applies. Proposed: fall back to the
observed window's reset, with the margin the print adapter applies; deciding
which window (five-hour or weekly) supplies it is part of the change. Optional
because the plan explicitly allows the unknown-reset policy.

### Read an imported interactive session's before window from its status log

The required fix plan keeps an imported interactive session's `After` window
from its stats record (`cmd/ploopy/history.go:142-144, 170-184`) and leaves
`Before` unknown. The durable `<stem>.hooks.status.jsonl` (`hooks.go:230`)
holds the samples, so a pre-prompt sample could restore `Before`, using unit
2.2's rule that a first post-request sample is not a baseline. Optional because
an unknown `Before` is honest; restoring it needs the prompt-acceptance time
from the hook log as well.

### Give the transcript decoder one integration point

`internal/harness/claude/transcript.go:126` (`TranscriptPath`) and `:73`
(`Transcript.Close`) have no production caller: the adapter takes
`hook.TranscriptPath` directly (`interactive.go:500-513`) and stops following by
cancelling `runCtx`. Proposed: either use `TranscriptPath(collector.Accepted())`
at startup or drop the unused exports, so the seam has one owner. Optional
because it is unused API, not a runtime defect.

## Test coverage

### `Final` after the transcript already holds the same text

`internal/harness/claude/transcript.go:104-121`: the usual Stop-hook ordering
(transcript text read first, then `Final` with the same text) is deduplicated
only by the scan over `t.said` at `:115-119`, which no test reaches. Proposed: a
test that reads the final record, then calls `Final` with the same text and
asserts `Said()` did not grow. Optional: the code is correct today.

### Cap-crossing cost tied to the subagent record

`internal/harness/claude/interactive_test.go:557-576` and its `cap` scenario
(`:795-798`) assert `CostUSD == 1.5`, a constant sent independently of the
sidechain record, so dropping the subagent observation would not fail the cost
assertion. Proposed: make the asserted value depend on the subagent
observation. Optional: the adapter trusts the native total and does no
arithmetic that could regress.

### `--claude-interactive` through command dispatch

`cmd/ploopy/main.go:167` (the only `applyTransport` call) is exercised only by
tests that call the helper directly (`cmd/ploopy/interactive_flag_test.go:64`).
Proposed: execute a session-starting command through the root with
`--claude-interactive` and with `=false` over a true file value, and assert the
shared `*claude.Harness.Interactive`. Optional: the wiring is present and
correct.

### The printed run line and the lending fallback

`cmd/ploopy/transport_selection_test.go:281, 298-306` test `transportSuffix` and
`lendingUsesClaude` directly; nothing asserts the line `runOnce` prints
(`cmd/ploopy/run.go:379-386`). Proposed: capture run output (`captureStdout`,
`cmd/ploopy/review_chain_test.go:418`) for a Claude primary, a Claude auxiliary
and a lent Claude subscription. Optional: the wiring is present and correct.

### The interactive landing transport question

`cmd/ploopy/land.go:585-606` (`askTransport` and the following
`setClaudeInteractive`) never runs in tests, which pass every flag and run
without a terminal. Proposed: make the form's application step injectable and
test that the answer reaches the repair agent's adapter. Optional: the flag and
file paths are covered and the form code reads correctly.

### The history "no transport" assertion that cannot fire

`cmd/ploopy/transport_record_test.go:47` looks for
`"opencode deepseek/deepseek-flash high  ("`, a shape the history line
(`cmd/ploopy/history.go:61-64`) never produces, so annotating a transportless
agent would not fail it. Proposed: assert the real line shape. Optional:
`transportsFor` is correct and the report test covers the equivalent.

### Transport survives `history --import`

`cmd/ploopy/history.go:137` copies `rec.Transport`, but the import fixtures
(`cmd/ploopy/night_test.go:16-26, 68-77`) carry none. Proposed: one fixture with
a transport, asserting it is kept, and one without, asserting it stays empty.
Optional: the copy is present and correct.

### The dev fake's transcript, statusline and paste paths

`dev/fakeagent/interactive.go` writes a native transcript (`:98, :121, :138`),
forwards statusline observations (`:130-135`, `:169-184`) and reads bracketed
paste (`:151-159`, `:265-286`), but no test in `dev/fakeagent` depends on any of
them: a reviewer removed each with a build overlay and the suite stayed green.
Proposed: in one interactive landing, assert a transcript-derived observation
(tokens or an `EventText`), the observed cost and a window
(`CostUSD == 0.42`, `After != nil`), and add one case with a prompt over 64 KiB.
Optional: the adapter-level tests cover these behaviours with their own fake,
and the dev fake works today.

### The real `ploopy hook` command path

`cmd/ploopy/main.go:43-51` dispatches `hook` to `runHook` (`cmd/ploopy/hook.go:26-35`),
but the test fakes call `claude.ForwardHook` directly
(`internal/harness/claude/interactive_test.go:111-119`,
`dev/fakeagent/interactive.go:210-220`); removing the dispatch arm left every
test green. Proposed: serve the actual `hook` subcommand from the fakes, as
`statusline` is, or add a command-level test through the binary entry point.
Optional: the bridge is present and small.
