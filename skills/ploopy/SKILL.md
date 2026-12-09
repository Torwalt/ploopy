---
name: ploopy
description: Work with ploopy in this repository — where plans live and how they move from written to landed, reading progress, starting a run detached from the agent session, the worktrees ploopy makes and how they are set up, repository settings, automation with follow-up and rescue, reviewing, closing and landing. Use whenever the author mentions ploopy, a plan's progress, starting, stopping or landing a plan, or a worktree for a plan.
---

# Working with ploopy

ploopy runs a plan one unit per fresh agent session and judges from git whether
each unit landed. It is a supervisor: it owns the plan's lifecycle, its branch,
its worktree and its progress. Ask it rather than reconstructing any of that
from git by hand.

## A plan's lifecycle

1. **Written.** A plan is a Markdown file in the plans directory (`docs/plans/`
   unless `.ploopy.toml` says otherwise), written with the `plan-writing`
   skill and committed on the default branch in the main checkout.
2. **Started.** `ploopy run` commits the plan there in its latest form if it is
   not yet, makes a branch named after it (`PLAYTEST_FIXES` →
   `playtest-fixes`) and a worktree for that branch at
   `<repo>.worktrees/<branch>`, then runs the units there. The main checkout
   must be on the default branch and stays the author's.
3. **In progress.** Progress is `<PLAN>.state.json` beside the plan, on the
   plan's branch. A review (`<PLAN>_REVIEW.md`) and the fix plan its triage
   writes (`<PLAN>_FIXES.md`) live on the same branch and belong to the plan.
4. **Landed.** `ploopy land <branch>` rebases the branch onto the default
   branch, runs the checks, closes the plan and its reviews and fix plans with
   their reports as commit bodies, fast-forwards the default branch, and removes
   the worktree and the branch. Pushing the default branch is the author's.

The plan on the default branch is the plan's identity: a plan exists while the
default branch holds it. The copy on its branch is the one that runs, and may
differ. Once a plan is gone from the default branch, any branch, backup or
worktree that still holds a copy is ignored.

## Reading where things stand

- `ploopy status` lists every open plan with the progress of the branch that got
  furthest, and where that is (`pass in ../repo.worktrees/pass`). Review and fix
  plans sit under the plan they descend from; `●` marks a run going on, with
  its unit, agent and how long it has run. `ploopy status <plan>` lists its
  units.
- `ploopy show <plan> <unit>` prints a unit's work order as a session sees it.
- `ploopy report <plan>` and `ploopy history` say what a plan or a unit took.
- `ploopy replay <plan> <unit>` says what a unit's session did.
- `ploopy lint` checks that plans parse the way the loop needs.

Never write a `.state.json` by hand. `ploopy mark <plan> <unit>
landed|skipped|pending` records a unit's status when the author asks for it.

## Shutdown watcher

When asked to power off once all plans have stopped, `ploopy poweroff` arms a
transient systemd user service. It checks every 60 seconds for live runs across
repositories; activity covers follow-ups, landing and the final push. Once none
remain it powers off only if the author is away (`$XDG_RUNTIME_DIR/away`, kept
by an idle daemon), after a notification and one more minute; if the author is
present it disarms itself. Errors stop it without powering off. Shutdown is
never a plan setting. `ploopy poweroff stop` cancels it;
`systemctl --user status ploopy-poweroff.service` inspects it. Only arm it when
asked.

## Starting a run

A run lasts hours and must outlive the agent session that starts it. Never run
`ploopy run` through your own shell tool, in the foreground or the background,
except with `--detach` or with `launch = "tmux"` in `.ploopy.toml`: then ploopy
starts the run in a tmux window of the current session, `ploopy-<PLAN>`, and
returns at once. It reuses the family's idle window; if busy, it uses the first
unused name with a suffix `_2`, `_3`, and so on. The tmux server owns the run,
so it survives your session.
Without tmux, ask the author to start it.

```sh
ploopy run --detach --plan <plan> --agent <agent> <flags>
```

Nobody answers a question in a detached window, so pass every choice as a flag
or set it in `.ploopy.toml`: `--plan` is required, and `--agent` unless
`[run]` names an agent and an effort. Add whatever the author asked for
(`--model`, `--effort`, `--units`, `--until`, `--push`,
`--claude-interactive`, …; `ploopy run --help` lists them). If the author did
not say which agent and the repository does not set one, ask before starting.
Keep Claude on the print transport unless the author asks otherwise; the
repository default or an explicit `--claude-interactive=false` decides the
rest. Run `ploopy lint` and `ploopy status` first. Start it from the main checkout:
ploopy finds or makes the worktree itself. `ploopy review <plan> --detach`
starts a review the same way. A plan, its reviews and its fix plans share one
window; a window busy with something else is refused.

Confirm it started with `ploopy status`. Do not stay to watch the run; its
progress lives in `<PLAN>.state.json` and in `ploopy status`. Never close a
run's window: the author closes them.

`ploopy adjust` changes a run going on, and `ploopy adjust --stop` stops it
after the current unit. Never kill a run's process or window.

## Models and subscriptions

OpenCode sessions use Ploopy's bundled `ploopy` primary agent. No OpenCode
profile needs installing in the repository. Ploopy injects it into the child's
`OPENCODE_CONFIG_CONTENT`, preserving other inline settings and leaving config
files untouched; `agent.ploopy` is reserved. The profile disables questions and
planning-mode transitions. Skills remain in the session prompt; model, effort
and provider credentials keep their usual configuration.

The default picker offers Claude Sonnet and Opus, Codex `gpt-6.1-sol`, and
OpenCode Go `opencode-go/deepseek-v4.1-flash` and direct DeepSeek API
`deepseek/deepseek-flash`, all at high effort. Repository
settings can replace a harness's lists with `[agents.claude]`, `[agents.codex]`
or `[agents.opencode]`, each with `models = [...]` and `efforts = [...]`.
Use the installed harness's model IDs; `opencode models` lists its IDs.
Explicit plan and flag settings can still name other supported choices.
`[agents.claude]` also takes `cache`, for print mode only: `"warm"` (the
default) runs Claude with the five-minute prompt cache and keeps it warm;
`"1h"` runs it with the hour's cache and no pings. Other values, and `cache`
under another agent, are refused. A ping is a trivial side question (what
`/btw` sends) that ploopy writes to the running session's stdin while a tool
call outlasts the cache. Claude Code answers it from the cached prefix, which
renews the cache; nothing enters the conversation. One goes out four minutes
after the session's last request, if the tool could still be running well past
the next expiry, at most 12 per real request. Warming stops for a session whose
ping errors, gets no real answer or none within a minute. Claude Code reports a
ping's tokens nowhere, so `ploopy report` shows the pings' count and estimated
tokens apart from the totals: estimates, never counted as savings.

DeepSeek Flash defaults to Go; select `deepseek/deepseek-flash` to use the API
directly. On Go, a reported usage limit hands the unit's existing
work to a fresh session on `deepseek/deepseek-flash`, without spending an
attempt or changing harness. Each session records its actual route. The next
session tries Go again after the reported reset, or after 30 minutes if the
CLI supplies no reset. Review and landing repair sessions use the same policy.
Go counts peak hours double, so Go and the API both follow the run's peak
setting. Auth and
other failures do not switch to the API.

`[agents.opencode.fallbacks]` maps a primary model ID to its fallback ID. An
explicit table replaces the defaults; `fallbacks = {}` under
`[agents.opencode]` disables automatic API fallback. Fallbacks cannot chain.
Provider configuration and authentication belong to the harness.

Claude and Codex still run only as selected or lent, keep their existing
reserves, and have no API fallback by default. Existing leases retain their
explicit model and effort.

## Claude's transport

Claude runs either as `claude -p` (print, the default) or as a genuine
interactive terminal session.

- Choose it with `--claude-interactive[=false]` on `run`, `review` or `land`,
  `[agents.claude] interactive = true|false`, or the board's `t transport`
  field. A flag wins over the file; absent both, print. The board and run
  description show the effective mode.
- The choice is settled at startup for every Claude session in the invocation:
  primary, secondary, rescue, triage, a lent subscription, a chained review or
  fix plan, and landing repair. A detached launch states it explicitly.
  `ploopy adjust`, plan front matter and last-run settings cannot change it.
- Interactive sessions need Linux or Darwin and Claude Code 2.1.287 or newer.
  Ploopy checks `claude --version` and refuses an older CLI or missing hook
  capability; it never silently falls back to print. Trust the checkout once
  with `claude`, sign in with `claude auth login`, and start from a normal
  shell. Ploopy does not answer trust, authentication, nesting or unknown
  startup dialogs.
- `--budget` and `--triage-budget` are enforced from Claude's native cost
  telemetry, including subagents. Observation is asynchronous, so the session
  can overshoot; the estimate is not an invoice. A managed status line, or lost
  cost telemetry, makes a requested cap an error instead of an unenforced one.
- Interactive mode ignores `cache`: prompt caching is left to Claude, and no
  warming pings or control requests are sent.
- Raw terminal output, lifecycle hooks and status-line observations are under
  `.ploopy/<plan>/logs/`. Stats and `ploopy history` tag each session with its
  transport; `ploopy report` and `ploopy replay` show it.

## Automation

`follow_up`, or `--follow-up` on a run, reviews an ordinary plan that completes
and then runs the fix plan its triage writes, in the same invocation; on a
review it runs that fix plan. A fix plan is never reviewed. A run limited by
`--until` or `--units`, or one that failed, does not go on to the next plan of
the chain. `--then fixes` is its deprecated alias.

`rescue`, `--rescue <harness|none>`, with `rescue_model` and `rescue_effort`,
names a stronger agent for the three places a run would otherwise stop on a
unit: its retries spent, sessions in a row that touch nothing, or a block the
second opinion confirmed. The rescue is read-only: it diagnoses, and it never
edits, commits or lands. At most two rescues run per unit per run. It answers:

- `RETRY` when the cause was outside the unit's work order, such as a provider
  failure or a stall. The unit runs again, told what was diagnosed.
- `DECIDED` when the unit stopped on a question the author would answer. The
  rescue decided it, and the next attempt keeps the decisions and records them
  in its handover.
- `BLOCKED` when only the author can unblock it. The unit is recorded blocked
  and the run stops.

A `DECIDED` rescue stood in for the author. Review its decisions before
landing: they are on the unit in `<PLAN>.state.json`, under *Rescued* in
`ploopy report <plan>` with the decisions in full, and in the run's closing
summary. Revisit one if the documents do not support it.

## Repository settings

`.ploopy.toml` at the repository root configures a repository once. Every key
is optional and unknown keys are refused. A flag wins over the plan's front
matter, then the file, then the last run, then the default. A value from the
file prefills the board and can still be changed there; the board says where a
prefilled value came from.

```toml
[run]
agent = "opencode"
model = "opencode-go/deepseek-v4.1-flash"
effort = "high"
secondary = "claude"                     # or "none"
secondary_model = "sonnet"
secondary_effort = "high"
peak = "wait"                            # wait | run
subscriptions = "all"                    # all | none | names
spend_all = false
push = true

[review]
mode = "collected"                      # collected | direct
triage_agent = "claude"
triage_model = "opus"
triage_effort = "high"
triage_budget = 0.0

[automation]
follow_up = true
rescue = "claude"                        # or "none"
rescue_model = "opus"
rescue_effort = "high"
```

With `[run] agent` and `effort` set, a detached run needs no flags beyond
`--plan`: `ploopy run --plan <plan> --detach`. `[run] push` is the documented
push key; the old top-level `push` still works, and `[run] push` wins when both
are given. `[automation]` sets the follow-up and the rescue agent, model and
effort; setting `rescue = "none"` turns the rescue off. When `rescue` is absent,
a run uses the last run's rescue, and then none.

## Worktrees

ploopy makes the worktree a plan runs in. Do not make one for a plan yourself,
and do not check a plan's branch out anywhere else: git allows a branch in one
checkout only.

A fresh worktree has none of what git does not carry: build outputs, installed
dependencies, local settings, an approved `.envrc`. The `setup` command in
`.ploopy.toml` readies it once, from inside it, before its first check. It sees
the main checkout as `$PLOOPY_MAIN`, to copy from, and may change only ignored
files. When a repository needs more than one line, `setup` runs a script it
keeps. To work in a plan's worktree by hand, go to the path `ploopy status`
names.

## Reviewing, closing, landing

- `ploopy review <plan>` offers collected review (unit sessions, seams, then
  frontier triage) or direct review (one frontier session against the complete
  branch change and plan). The board selects the mode; `[review] mode` prefills
  it, and `--review-mode collected|direct` also works on `run --follow-up`.
  Both modes use `triage_*` settings for the frontier session. Implementation
  settings choose the agent that runs fixes. A written review keeps its mode.
  Direct review records the first landed unit's base and branch tip, including
  previous fixes; `--since` is only for collected reviews.
- Both modes write a fix plan only for evidenced defects, regressions, violated
  repository rules or unmet plan requirements. Optional improvements go into
  one issue per review pass, left for a later interactive session to organize
  or discard. Unsupported concerns are dropped. Zero findings is success.
  With follow-up on, a fix plan runs in the same invocation only when present.
- Without configuration, optional findings are committed to
  `<PLAN>_FOLLOWUPS_<reviewed-head>.md` beside the plan and survive closing it.
  `[review] followups_instructions` names a Markdown file inlined into both
  modes' frontier sessions; `followups_paths` declares permitted Markdown output
  paths or globs, with `*` confined to one directory. Configure both together.
  The reviewer may change one follow-up document and links it from For the
  author. For Benchpress, instruct it to read the repository's benchpress skill,
  create one open topic for the pass, reuse it on retries, leave NEXT.md alone,
  and run `benchpress lint`. Ploopy executes no hook command.
- `[review] ledger` names a `.jsonl` file both modes may append to, one JSON
  object a line, never changing a line already there; ploopy refuses a review
  that does. The order names the agent that landed each reviewed unit. What a
  line holds is the repository's to say.
- Review history and stats record `review_mode`, `review_base` and `review_head`
  alongside time and cost for comparisons.
- `ploopy land [branch...]` is how finished work reaches the default branch. It
  refuses while a plan of a branch has open units. With no branch named, it
  offers the branches of the finished plans the default branch holds; a branch
  named outright may be any branch, a plan's or not.
- Several branches land as one batch, in the order named; `--all` takes every
  finished plan's branch in the order the plans are found. ploopy chooses no
  order: when the order matters, decide it yourself (fewest conflicts first,
  from the files the branches share) and name the branches in it.
- Every branch of a batch is checked before the first lands. One that then
  does not land is skipped and the rest go on; the command fails naming it.
  The default branch is moved only by a whole landing, never part of one.
- Each repair session leaves a note of what it decided; later repairs of the
  batch are handed the accepted ones. They are in
  `.git/ploopy/land/<branch>/notes-*.md`, beside the sessions' logs.
- `ploopy close <plan>` drops a plan from the default branch without landing
  it, leaving its branch alone; on a review or fix plan it closes that one on
  its branch.

Landing and closing change the default branch: do either only when the author
asks.
