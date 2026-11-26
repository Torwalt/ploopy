---
reviews: docs/plans/CLAUDE_INTERACTIVE.md
test: no
review-base: c80d9ba66737df327c26e2597b9b7bc9d30751a4
review-head: 06b7488af4edb21426ad4dd466c1691ac37da21d
---

# Review of CLAUDE_INTERACTIVE

Status: written by `ploopy review` on 2026-11-26 against
`06b7488af4edb21426ad4dd466c1691ac37da21d`. It reviews 10 landed units of
`docs/plans/CLAUDE_INTERACTIVE.md`.

Only required fixes go into `docs/plans/CLAUDE_INTERACTIVE_FIXES.md`: evidenced
defects, regressions, violated repository rules or unmet plan requirements.
Useful optional improvements go into one follow-up issue for this review pass,
using the session's persistence instructions. Unsupported concerns are dropped.
Zero fixes and zero optional findings is a successful review. Explain required
design choices and their alternatives under *For the author*.

Each collecting unit reads one landed unit's work order, handover and commits,
and writes findings without changing the repository. The seams unit, when
present, checks integration. The triage weighs every finding that holds,
separates required fixes from optional improvements, and writes the fix plan
with recommended design choices only for required fixes.

## Stage 1 — Collect

### 1.1 Review 1.1 Own an interactive child through a PTY

Review: 1.1

**Goal:** findings on unit 1.1 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Own an
interactive child through a PTY*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.2 Review 1.2 Collect isolated native lifecycle hooks

Review: 1.2

**Goal:** findings on unit 1.2 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Collect
isolated native lifecycle hooks*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.3 Review 1.3 Decode native transcripts into session events

Review: 1.3

**Goal:** findings on unit 1.3 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Decode
native transcripts into session events*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.4 Review 2.1 Run one full interactive Claude session

Review: 2.1

**Goal:** findings on unit 2.1 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Run one
full interactive Claude session*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.5 Review 2.2 Preserve usage windows, rate limits and spending caps

Review: 2.2

**Goal:** findings on unit 2.2 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Preserve
usage windows, rate limits and spending caps*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.6 Review 3.1 Wire the flag and repository default through every session role

Review: 3.1

**Goal:** findings on unit 3.1 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Wire the
flag and repository default through every session role*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.7 Review 3.2 Offer the transport in interactive selection

Review: 3.2

**Goal:** findings on unit 3.2 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Offer the
transport in interactive selection*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.8 Review 3.3 Record the transport without changing judgement

Review: 3.3

**Goal:** findings on unit 3.3 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Record
the transport without changing judgement*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.9 Review 4.1 Exercise supervision through a fake interactive CLI

Review: 4.1

**Goal:** findings on unit 4.1 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Exercise
supervision through a fake interactive CLI*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.10 Review 4.2 Document the supported feature and verify packaging

Review: 4.2

**Goal:** findings on unit 4.2 of `docs/plans/CLAUDE_INTERACTIVE.md`, *Document
the supported feature and verify packaging*, against its work order.

**Done when:** the findings file is written and the repository is unchanged.

### 1.11 Review the seams between the units

Review: seams

**Goal:** findings on the contracts the reviewed units share, work one left for
another, and required documentation none updated.

**Done when:** the findings file is written and the repository is unchanged.

## Stage 2 — Triage

### 2.1 Weigh the findings

Review: triage
Agent: claude
Model: opus
Effort: high

**Goal:** evidence checked, duplicates merged, required fixes separated from
optional improvements and unsupported concerns dropped; a fix plan only for
required fixes, with any necessary design decisions resolved; optional findings
persisted together in one issue.

**Done when:** the review summary is committed under *For the author*, the fix
plan when necessary lints clean, and any optional findings are committed in one
follow-up document linked from the summary. No source or tests changed.


## For the author

24 findings: 2 slips, 4 gaps and 3 design findings go to
`docs/plans/CLAUDE_INTERACTIVE_FIXES.md` in 8 units; 3 required design
recommendations are explained below; 1 was dropped. 14 optional improvements
are collected in
[follow-up issue](CLAUDE_INTERACTIVE_FOLLOWUPS_06b7488af4ed.md), for later
interactive organization or disposal.

Required, by fix unit:

- 1.1 (slips, from 1.3 F1 and F2): `Transcript.Follow` returns on a blank path
  before closing `Events()`, which can hang `reap`; and a record being dropped
  past 64 MiB still accumulates without bound.
- 1.2 (gap, from 2.1 F1): a pasted prompt blocked on a non-reading terminal is
  not released by `PTY.Close`, so cancellation or timeout hangs `Wait`.
- 1.3 (D1, from 2.1 F2), 1.4 (D2, from 2.1 F3), 1.5 (D3, from 2.2 F1): below.
- 1.6 (gap, from 2.2 F2): a `statusLine` in `managed-settings.d/*.json` (which
  2.1.287 reads) is not detected, so a cap is accepted and fails after the spend.
- 1.7 (gap, from 3.2 F1): the run line omits the transport when Claude runs only
  as a unit's own agent, such as a review triage.
- 1.8 (gap, from the seams F1): `history --import` overwrites an interactive
  session's recorded window with nil by parsing its raw PTY log as stream-json.

### Which terminal text may count as a startup dialog?

`sawOutput` scans the whole terminal tail for dialog phrases until
`UserPromptSubmit` is accepted, and the TUI can render the work order first, so
prose like "Do you want to…" or "(y/n)" aborts a valid session. Stopping the
scan at some moment depends on frame ordering nobody has verified.

- **Recommended:** ignore a match whose text occurs in the prompt; it is
  independent of timing and still never answers a real dialog.
- **Alternatives:** stop scanning at the first ready footer (a positional
  prompt can share that frame); stop at `SessionStart` (assumes every startup
  screen precedes it, and loses later auth text); strip the prompt from the
  tail (fragile against wrapping).
- **Planned as:** D1, unit 1.3.

### How should `Spec.Extra` treat short-option clusters?

`-pc` and `-r<uuid>` pass validation and start print mode or resume a session.
Parsing them properly needs a table of which short options take values.

- **Recommended:** refuse every single-dash token longer than two characters
  and point to separate or long options; it cannot launch another mode.
- **Alternatives:** parse clusters against a maintained short-option table
  (exact but brittle across CLI versions); refuse only clusters containing
  `p`, `c`, `r` or `w` (misreads attached values such as `-dapi`).
- **Planned as:** D2, unit 1.4.

### When has required cost telemetry failed during work?

With a cap, one cost sample followed by silence leaves the cap unenforced and
`Wait` error-free. The status line only refreshes when something renders, so
time alone does not show failure.

- **Recommended:** after a first cost sample, a status sample without cost (or
  undecodable), or transcript usage not followed by a cost sample within 30 s,
  stops the session with an explicit error, not `Exhausted`.
- **Alternatives:** a pure time-based liveness bound (stops long tool runs
  that spend nothing); a check only at `finish` (keeps spending past the cap);
  reporting wrapper forwarding failures through a file (more plumbing, misses
  observations that omit cost).
- **Planned as:** D3, unit 1.5. The 30 s lag is provisional.

### Dropped

- F1 from 1.1: the stale Nix vendor hash in `da9b2a1` was corrected by the next
  landed commit `1e676bc`; `flake.nix:39` holds the right hash at the reviewed
  head, so there is nothing to fix.
