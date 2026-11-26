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

