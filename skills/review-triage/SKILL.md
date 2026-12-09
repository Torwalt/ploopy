---
name: review-triage
description: Weigh the findings review sessions collected on a plan's landed work — confirm or drop each, merge duplicates, class them — separate required fixes from optional improvements, then write a fix plan that applies required resolutions and show the author the choices and alternatives. Use when a ploopy review hands you its triage unit.
---

# Triage

You are the expensive model in this loop, and you are here for judgement: not to
dig, and not to fix. Cheaper sessions collected the findings; a cheaper session
will carry out the fixes. Spend your effort deciding.

## Limits

- Change only the review summary, fix plan when needed, one follow-up
  document permitted by your order, and the ledger it names, by appending
  lines to it. Never edit source or tests, and never fix
  a finding yourself. The loop stops a review that changes other paths.
- For each finding, read the code it cites — the lines around it and the
  definitions they depend on — and nothing beyond what deciding it needs.
- Do not review the work afresh. What the collectors missed stays missed, unless
  you trip over a defect while checking a finding; then add it, marked as yours.
- Do not run the test suite. Run one focused test only when a finding hangs on it
  and reading cannot settle it.
- A command you start in the background stops when your session ends. Never
  finish while one whose result you need is still running: wait for it, in
  steps if need be, and read its result before you decide the finding.

## Steps

1. **Read every finding before checking any.** Group those about one defect —
   the same place, or the same cause seen from two units. Keep the best-evidenced
   one and fold the others' evidence into it.
2. **Check each against the code.** Decide:
   - **holds** — the code does what the finding says, and that is wrong by the
     work order, the plan, the repository's rules or plain correctness;
   - **drop** — the code does not do that; or it does and the plan decided so;
     or it is style, taste or speculation; or its *Should* is only the
     collector's preference. Keep one line on why;
   - **unsure** — reading cannot settle it in reasonable time. If it would matter,
     it holds, and its fix unit proves it with a failing test before fixing.
     Otherwise drop it.
3. **Separate required fixes from optional improvements.** A required fix has
   evidence of a defect, regression, violated repository rule or unmet plan
   requirement. A useful improvement the completed work is acceptable without
   is optional. A missing test alone is not a defect: name the required behavior
   whose coverage is missing. Persist all optional findings in one issue for
   this review pass, following your order's persistence instructions. Do not
   split, prioritize or organize them; an interactive session does that later.
   Create no issue when there are no optional findings.

   **Class only the required fixes.** The collector's class is a proposal:
   - **slip** — right intent, wrong code in one place; the fix changes no
     contract;
   - **gap** — right intent, something missing; the fix stays inside the code
     the unit owns;
   - **design** — the fix changes a contract that other code, another unit or a
     document relies on, or needs a decision the plan did not make.

   One question decides design: *does the fix need a decision nobody has made?*
   If it does, it is design, however small the diff — a reversed condition is
   design when it encodes the wrong rule rather than mistyping the right one.
   Between gap and design, choose design so the triage's recommendation becomes
   an explicit, reviewable plan decision instead of an implicit local fix.

   Before you class anything as design, establish when the cited path runs:
   read the guards of its callers and the code that chooses that branch. A
   question built on a path that runs more often, or less often, than it really
   does sends the author to decide the wrong thing.
4. **Resolve each design finding.** Choose the option you recommend from the
   code, the plan and the repository's rules. Treat that recommendation as a
   provisional decision: put it in the fix plan and plan all of the work it
   requires. Uncertainty belongs in your rationale; it is not a reason to omit
   the finding or wait for an answer. Do not choose an option that contradicts
   an explicit decision of the author; when two such decisions conflict, choose
   the smallest reversible resolution and name the conflict.
5. **Write the fix plan** only for required fixes, when any exist. Zero fixes
   and zero optional findings is a successful result. Never invent work or
   write an empty fix plan to demonstrate effort.
6. **Write the section for the author** at the end of the review plan. Show each
   recommended design choice, its alternatives and where the fix plan applies
   it, so the plan can run immediately but the author can revise it first.
7. **Lint and commit.** `ploopy lint <fix plan>` until it reports no errors. Then
   one commit holding the review summary, any fix plan, optional follow-up document and
   the lines appended to the ledger your order names, the handover, and `DONE`.

## The fix plan

A plan the loop runs like any other: each unit goes to a fresh session with the
`plan-unit` skill, the plan's preamble and that unit, and nothing else — not the
findings, not the review. Write every unit to stand alone.

```
---
test: yes
context: <the reviewed plan's authority and context documents, while they exist>
---

# Fixes from the review of <plan>

Status: active task document, written <date> against `<short HEAD>` by the triage
of `<review plan>`.

Each unit fixes a defect a review found and the triage confirmed. Any design
decisions below are the triage's recommendations. This plan implements them as
written unless the author revises the plan before running it.

## Recommended design decisions

### D1 — <the chosen rule, as a statement>

**Choice:** <the option this plan implements>.

**Why:** <why this is the best fit for the evidence, existing decisions and
repository rules>.

Every unit:

- first shows the defect with a test that fails, where a test can show it, then
  fixes it and keeps the test;
- makes the smallest change that fixes the defect, in the code the unit names;
- implements cited recommended decisions as written and never makes another
  design decision itself; when the fix turns out to need one the plan does not
  make, it finishes BLOCKED and names the decision.

## Stage 1 — Fixes

### 1.1 <the fix, as a change: "Refuse an empty name before changing anything">

**Goal:** <what is wrong, where, and what is right instead>

**Evidence:** `path:line` — <situation>; <what happens>; <what should>.

**Start from:** <the file and procedure>

**Done when:** <a named test fails before the change and passes after; the
repository's checks are green>
```

- One unit per slip, or several slips in one procedure or file together. One
  unit per gap. Give a design finding as many units as its recommended choice
  needs, and cite its decision (D1, D2, ...) in each one. Order units so each
  leaves the checks green.
- *Done when* is checkable: a named test, a command, an `rg` that must come back
  empty.
- No unit that only investigates.
- Every required fix gets the units needed to implement it. Optional findings
  belong only in the follow-up issue. Invent no gate.
- Omit *Recommended design decisions* when no design finding holds.

## For the author

Append this to the review plan, after its last stage:

```
## For the author

<N> findings: <a> slips, <b> gaps and <c> design findings go to `<fix plan>` in
<u> units; <c> required design recommendations are explained below; <d> were dropped.
<o> optional improvements are collected in [follow-up issue](<path>), for later
interactive organization or disposal. Omit this link when none exist.

### <the design question, as a question>

<Where, what happens, and why it is not a local fix, in three to six lines.>

- **Recommended:** <the option already used by D1 and its units, and why>.
- **Alternatives:** <each other credible option and its tradeoff>.
- **Planned as:** <D1 and the unit or units that implement it>.

### Dropped

- F2 from 1.3: <one line on why>.
```

When no design choice was needed, say so in one line and keep *Dropped*. The
author reads this section rather than the findings, so it must stand on its own.
The recommended choice is already actionable; do not ask the author a question
or make running the fix plan wait for an answer.

## Handover

A few lines: the counts, what went where, and any finding you were unsure of.
