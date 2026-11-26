package main

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Torwalt/ploopy/internal/config"
	"github.com/Torwalt/ploopy/internal/control"
	"github.com/Torwalt/ploopy/internal/lease"
	"github.com/Torwalt/ploopy/internal/loop"
	"github.com/Torwalt/ploopy/internal/plan"
	"github.com/Torwalt/ploopy/internal/review"
	"github.com/Torwalt/ploopy/internal/ui"
)

// boardTransport is the transport field, when the board offers one.
func boardTransport(t *testing.T, sb *settingsBoard) (ui.BoardField, bool) {
	t.Helper()
	_, run := columnByTitle(t, sb.board, "Run")
	for _, field := range run.Fields {
		if field.Key == 't' {
			return field, true
		}
	}
	return ui.BoardField{}, false
}

func boardForTransport(t *testing.T, e *env, p *plan.Plan, args ...string) *settingsBoard {
	t.Helper()
	cmd, f := settingsCommand(t, args...)
	s, g, err := givenSettings(cmd, e, p, f)
	if err != nil {
		t.Fatal(err)
	}
	fill(e, &s, g, nil)
	return newSettingsBoard(context.Background(), e, p, g, &s, "pass", 3)
}

func TestTheBoardOffersClaudeTransportForAPrimary(t *testing.T) {
	e := boardEnv(t)
	p := plan.Parse("---\nagent: claude\n---\n", "docs/plans/PASS.md")
	board := boardForTransport(t, e, p)

	field, ok := boardTransport(t, board)
	if !ok {
		t.Fatal("a Claude-only run offers no transport")
	}
	if got := *field.Value; got != transportPrint {
		t.Fatalf("the transport starts as %q, want print", got)
	}
	if field.Locked != "" || field.Source != "" {
		t.Fatalf("print is locked with %q from %q, want the editable default", field.Locked, field.Source)
	}
}

func TestARepositoryTransportPrefillsTheBoard(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value bool
		want  string
	}{
		{"interactive", true, transportInteractive},
		{"print", false, transportPrint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := boardEnv(t)
			e.cfg = interactiveConfig(tc.value)
			e.harnesses = allHarnesses(e.cfg)
			p := plan.Parse("---\nagent: claude\n---\n", "docs/plans/PASS.md")
			board := boardForTransport(t, e, p)

			field, ok := boardTransport(t, board)
			if !ok {
				t.Fatal("a Claude-only run offers no transport")
			}
			if got := *field.Value; got != tc.want {
				t.Fatalf("the transport is %q, want the file's %q", got, tc.want)
			}
			if field.Locked != "" {
				t.Fatalf("the file value is locked with %q, want editable", field.Locked)
			}
			if field.Source != "from .ploopy.toml" {
				t.Fatalf("the file value says %q, want .ploopy.toml", field.Source)
			}
		})
	}
}

func TestAClaudeTransportFlagLocksTheBoard(t *testing.T) {
	for _, tc := range []struct {
		name string
		file bool
		args []string
		want string
	}{
		{"flag true", false, []string{"--claude-interactive"}, transportInteractive},
		{"flag false over a true file", true, []string{"--claude-interactive=false"}, transportPrint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := boardEnv(t)
			e.cfg = interactiveConfig(tc.file)
			e.harnesses = allHarnesses(e.cfg)
			p := plan.Parse("---\nagent: claude\n---\n", "docs/plans/PASS.md")
			board := boardForTransport(t, e, p, tc.args...)

			field, ok := boardTransport(t, board)
			if !ok {
				t.Fatal("a Claude-only run offers no transport")
			}
			if got := *field.Value; got != tc.want {
				t.Fatalf("the transport is %q, want the flag's %q", got, tc.want)
			}
			if field.Locked != "from a flag" {
				t.Fatalf("the flag is locked with %q", field.Locked)
			}
			if field.Source != "" {
				t.Fatalf("a locked flag still says it came from %q", field.Source)
			}
		})
	}
}

func TestTheBoardShowsTheTransportWhenClaudeIsAnAuxiliary(t *testing.T) {
	e := boardEnv(t)
	p := plan.Parse("", "docs/plans/PASS.md")
	cases := []struct {
		name string
		args []string
	}{
		{"secondary", []string{"--agent", "opencode", "--effort", "high", "--secondary", "claude", "--secondary-effort", "high"}},
		{"rescue", []string{"--agent", "opencode", "--effort", "high", "--rescue", "claude", "--rescue-effort", "high"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			board := boardForTransport(t, e, p, tc.args...)
			if _, ok := boardTransport(t, board); !ok {
				t.Fatalf("a run with Claude as its %s offers no transport", tc.name)
			}
		})
	}

	t.Run("triage", func(t *testing.T) {
		cmd, f := settingsCommand(t, "--agent", "opencode", "--effort", "high")
		s, g, err := givenSettings(cmd, e, p, f)
		if err != nil {
			t.Fatal(err)
		}
		fill(e, &s, g, nil)
		tri := review.Triage{Agent: "claude", Model: "opus", Effort: "high"}
		board := newReviewBoard(context.Background(), e, p, g, &s, "pass", 3, tri, nil, nil, "")
		if _, ok := boardTransport(t, board); !ok {
			t.Fatal("a review whose triage is Claude offers no transport")
		}
	})

	t.Run("lending", func(t *testing.T) {
		if err := lease.Save(lease.File{Leases: []lease.Lease{{Harness: "claude", Kind: lease.Open}}}); err != nil {
			t.Fatal(err)
		}
		board := boardForTransport(t, e, p, "--agent", "opencode", "--effort", "high")
		if _, ok := boardTransport(t, board); !ok {
			t.Fatal("a run lent Claude offers no transport")
		}
	})
}

func TestTheAdjustBoardDoesNotOfferTheTransport(t *testing.T) {
	e := boardEnv(t)
	live := liveRun(t, e, control.Settings{})
	board := newAdjustBoard(context.Background(), e, live)
	if _, ok := boardTransport(t, board); ok {
		t.Fatal("the adjust board offers a transport, but only a run's start settles it")
	}
}

func TestSwitchingRolesKeepsTheTransportChoice(t *testing.T) {
	e := boardEnv(t)
	e.cfg = config.Default()
	e.cfg.Run.Agent = "opencode"
	p := plan.Parse("", "docs/plans/PASS.md")
	board := boardForTransport(t, e, p)

	field, ok := boardTransport(t, board)
	if !ok {
		t.Fatal("a run that can switch to Claude offers no transport")
	}
	if got := *field.Value; got != transportPrint {
		t.Fatalf("the transport starts as %q, want print", got)
	}
	at, _ := columnByTitle(t, board.board, "Run")
	key(board.board, rune('1'+at))
	key(board.board, 't')
	if got := board.transport; got != transportInteractive {
		t.Fatalf("the board chose %q, want interactive", got)
	}

	key(board.board, '1')
	key(board.board, 'a')
	if got := board.s.Harness; got != "claude" {
		t.Fatalf("the agent switched to %q, want claude", got)
	}
	if field, ok = boardTransport(t, board); !ok {
		t.Fatal("switching the agent to Claude lost the transport")
	} else if got := *field.Value; got != transportInteractive {
		t.Fatalf("switching the agent changed the transport to %q", got)
	}

	key(board.board, 'a')
	if got := board.s.Harness; got != "opencode" {
		t.Fatalf("the agent switched back to %q, want opencode", got)
	}
	if field, ok = boardTransport(t, board); !ok {
		t.Fatal("the transport is gone though Claude can still take a role")
	} else if got := *field.Value; got != transportInteractive {
		t.Fatalf("switching away from Claude changed the transport to %q", got)
	}
}

func TestTheBoardsTransportSurvivesADetachedLaunch(t *testing.T) {
	e := boardEnv(t)
	e.cfg = interactiveConfig(false)
	e.harnesses = allHarnesses(e.cfg)
	p := plan.Parse("---\nagent: claude\n---\n", "docs/plans/PASS_REVIEW.md")
	cmd, f := settingsCommand(t)
	s, g, err := givenSettings(cmd, e, p, f)
	if err != nil {
		t.Fatal(err)
	}
	fill(e, &s, g, nil)
	board := newSettingsBoard(context.Background(), e, p, g, &s, "pass", 3)
	chosen, err := board.start(func() error {
		at, _ := columnByTitle(t, board.board, "Run")
		key(board.board, rune('1'+at))
		key(board.board, 't')
		board.board.Update(tea.KeyMsg{Type: tea.KeyEnter})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !chosen.interactive {
		t.Fatal("the board's interactive choice did not reach the resolved run")
	}
	if !claudeInteractive(e.harnesses) {
		t.Fatal("the board's choice did not reach the shared Claude adapter")
	}

	args := launchArgs(cmd, f, p, chosen)
	child := newRun(e)
	if err := child.ParseFlags(args[1:]); err != nil {
		t.Fatalf("launched arguments %v: %v", args, err)
	}
	got, err := child.Flags().GetBool(claudeInteractiveFlag)
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatalf("the detached run starts interactive=%v, want true", got)
	}
}

func TestTheRunOutputNamesTheClaudeTransportWithoutAPromise(t *testing.T) {
	e := boardEnv(t)
	claudeAgent := loop.Agent{Harness: e.harnesses.Get("claude")}
	for _, tc := range []struct {
		name        string
		chosen      chosenRun
		want        string
		wantNothing bool
	}{
		{"interactive", chosenRun{agent: claudeAgent, interactive: true}, ", claude interactive", false},
		{"print", chosenRun{agent: claudeAgent}, ", claude print", false},
		{"auxiliary", chosenRun{agent: loop.Agent{Harness: e.harnesses.Get("opencode")},
			secondary: &loop.Agent{Harness: e.harnesses.Get("claude")}, interactive: true}, ", claude interactive", false},
		{"no Claude", chosenRun{agent: loop.Agent{Harness: e.harnesses.Get("opencode")}}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := transportSuffix(tc.chosen, nil)
			if got != tc.want {
				t.Fatalf("the run says %q, want %q", got, tc.want)
			}
			if tc.wantNothing {
				return
			}
			lower := strings.ToLower(got)
			for _, claim := range []string{"save", "saving", "cheaper", "budget"} {
				if strings.Contains(lower, claim) {
					t.Fatalf("the transport line claims %q: %q", claim, got)
				}
			}
		})
	}
}

func TestTheRunOutputNamesClaudeAUnitBrings(t *testing.T) {
	e := boardEnv(t)
	opencode := loop.Agent{Harness: e.harnesses.Get("opencode")}
	chosen := chosenRun{agent: opencode, interactive: true}

	review := plan.Parse("---\nagent: opencode\n---\n\n## Stage 1 — Collect\n\n"+
		"### 1.1 Weigh the findings\n\nReview: triage\nAgent: claude\nModel: opus\nEffort: high\n\n"+
		"**Goal:** weigh them.\n", "docs/plans/PASS_REVIEW.md")
	if got := transportSuffix(chosen, review); got != ", claude interactive" {
		t.Fatalf("the run says %q, want the Claude unit's transport", got)
	}

	plain := plan.Parse("---\nagent: opencode\n---\n\n## Stage 1 — Build\n\n"+
		"### 1.1 Build it\n\n**Goal:** build.\n", "docs/plans/PASS.md")
	if got := transportSuffix(chosen, plain); got != "" {
		t.Fatalf("a run without Claude in any role says %q", got)
	}
}

func TestLendingClaudeCountsForTheRunOutput(t *testing.T) {
	e := boardEnv(t)
	lending := &loop.Lending{Leases: []loop.Lease{{Agent: loop.Agent{Harness: e.harnesses.Get("claude")}}}}
	if !lendingUsesClaude(lending) {
		t.Fatal("a lent Claude subscription does not count as a Claude session")
	}
	if lendingUsesClaude(&loop.Lending{Leases: []loop.Lease{{Agent: loop.Agent{Harness: e.harnesses.Get("opencode")}}}}) {
		t.Fatal("an opencode-only lending counts as a Claude session")
	}
}

func TestALandingRepairTakesTheFlagAndFileTransport(t *testing.T) {
	for _, tc := range []struct {
		name string
		file bool
		args []string
		want bool
	}{
		{"file true", true, nil, true},
		{"file false", false, nil, false},
		{"flag true", false, []string{"--claude-interactive"}, true},
		{"flag false over a true file", true, []string{"--claude-interactive=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := mainRepo(t)
			e.cfg = interactiveConfig(tc.file)
			e.harnesses = allHarnesses(e.cfg)
			args := append([]string{"--agent", "claude", "--model", "opus", "--effort", "high", "--budget", "0"}, tc.args...)
			cmd, f := landCommandFor(t, args...)
			agent, err := chooseLander(context.Background(), cmd, e, f)
			if err != nil {
				t.Fatal(err)
			}
			if got := interactiveHarness(t, agent.Harness).Interactive; got != tc.want {
				t.Fatalf("the landing repair starts interactive=%v, want %v", got, tc.want)
			}
		})
	}
}
