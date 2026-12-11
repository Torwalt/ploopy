package main

import (
	"context"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Torwalt/ploopy/internal/config"
	"github.com/Torwalt/ploopy/internal/control"
	"github.com/Torwalt/ploopy/internal/harness"
	"github.com/Torwalt/ploopy/internal/harness/claude"
	"github.com/Torwalt/ploopy/internal/lease"
	"github.com/Torwalt/ploopy/internal/loop"
	"github.com/Torwalt/ploopy/internal/plan"
)

func interactiveConfig(value bool) config.Config {
	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{"claude": {Interactive: boolValue(value)}}
	return cfg
}

func interactiveHarness(t *testing.T, h harness.Harness) *claude.Harness {
	t.Helper()
	c, ok := h.(*claude.Harness)
	if !ok {
		t.Fatalf("%s is not the Claude adapter", h.Name())
	}
	return c
}

func landCommandFor(t *testing.T, args ...string) (*cobra.Command, *landFlags) {
	t.Helper()
	f := &landFlags{}
	cmd := &cobra.Command{Use: "land"}
	flags := cmd.Flags()
	flags.StringVar(&f.agent, "agent", "", "")
	flags.StringVar(&f.model, "model", "", "")
	flags.StringVar(&f.effort, "effort", "", "")
	flags.Float64Var(&f.budget, "budget", 0, "")
	addClaudeInteractiveFlag(cmd, &f.interactive)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return cmd, f
}

func TestClaudePrintsUnlessTheFileOrFlagSaysOtherwise(t *testing.T) {
	for _, tc := range []struct {
		name string
		file bool
		args []string
		want bool
	}{
		{"absent", false, nil, false},
		{"file true", true, nil, true},
		{"file false", false, nil, false},
		{"flag true over file false", false, []string{"--claude-interactive"}, true},
		{"explicit false over file true", true, []string{"--claude-interactive=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &env{harnesses: allHarnesses(interactiveConfig(tc.file))}
			cmd, _ := settingsCommand(t, tc.args...)
			if err := applyTransport(cmd, e.harnesses); err != nil {
				t.Fatal(err)
			}
			if got := claudeInteractive(e.harnesses); got != tc.want {
				t.Fatalf("interactive %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTheTransportFlagIsOnEverySessionStartingCommand(t *testing.T) {
	for _, cmd := range []*cobra.Command{newRun(&env{}), newReview(&env{}), newLand(&env{})} {
		flag := cmd.Flags().Lookup(claudeInteractiveFlag)
		if flag == nil {
			t.Fatalf("%s starts sessions but has no --%s", cmd.Name(), claudeInteractiveFlag)
		}
		if flag.Usage == "" {
			t.Fatalf("%s does not describe --%s", cmd.Name(), claudeInteractiveFlag)
		}
	}
	for _, cmd := range []*cobra.Command{
		newStatus(&env{}), newShow(&env{}), newLint(&env{}), newMark(&env{}),
		newReplay(&env{}), newReport(&env{}), newHistory(&env{}), newLend(&env{}),
		newClose(&env{}), newAdjust(&env{}), newSkills(&env{}),
	} {
		if cmd.Flags().Lookup(claudeInteractiveFlag) != nil {
			t.Errorf("%s starts no sessions but offers --%s", cmd.Name(), claudeInteractiveFlag)
		}
	}
}

func TestAClaudeSecondaryAndRescueCarryTheChosenTransport(t *testing.T) {
	e := boardEnv(t)
	e.harnesses = allHarnesses(interactiveConfig(true))
	p := plan.Parse("", "docs/plans/PASS.md")
	cmd, f := settingsCommand(t,
		"--agent", "opencode", "--effort", "high",
		"--secondary", "claude", "--secondary-effort", "high",
		"--rescue", "claude", "--rescue-effort", "high")
	s, g, err := givenSettings(cmd, e, p, f)
	if err != nil {
		t.Fatal(err)
	}
	fill(e, &s, g, nil)
	chosen, err := resolveSettings(e, s)
	if err != nil {
		t.Fatal(err)
	}
	if chosen.agent.Harness.Name() != "opencode" {
		t.Fatalf("the primary is %s, want opencode", chosen.agent.Harness.Name())
	}
	if chosen.secondary == nil || !interactiveHarness(t, chosen.secondary.Harness).Interactive {
		t.Fatal("the Claude secondary lost the interactive transport")
	}
	if chosen.rescue == nil || !interactiveHarness(t, chosen.rescue.Harness).Interactive {
		t.Fatal("the Claude rescue lost the interactive transport")
	}
	if !chosen.interactive {
		t.Fatal("the run would launch its Claude sessions in print mode")
	}
}

func TestTheTriageAndLendingRolesCarryTheChosenTransport(t *testing.T) {
	e, _ := worktreeRepo(t, nil)
	e.harnesses = allHarnesses(interactiveConfig(true))
	cmd, f := triageCommand(t, "--triage-agent", "claude")
	triage, err := chooseTriage(context.Background(), cmd, e, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !interactiveHarness(t, e.harnesses.Get(triage.Agent)).Interactive {
		t.Fatal("the Claude triage lost the interactive transport")
	}

	lending, err := lendingFromLeases(e.harnesses, "opencode",
		[]lease.Lease{{Harness: "claude", Kind: lease.Open}}, "all", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(lending.Leases) != 1 || !interactiveHarness(t, lending.Leases[0].Harness).Interactive {
		t.Fatal("a lent Claude subscription lost the interactive transport")
	}
}

func TestALandingRepairCarriesTheChosenTransport(t *testing.T) {
	e := mainRepo(t)
	e.harnesses = allHarnesses(interactiveConfig(true))
	cmd, f := landCommandFor(t, "--agent", "claude", "--model", "opus", "--effort", "high", "--budget", "0")
	agent, err := chooseLander(context.Background(), cmd, e, f)
	if err != nil {
		t.Fatal(err)
	}
	if !interactiveHarness(t, agent.Harness).Interactive {
		t.Fatal("the Claude landing repair lost the interactive transport")
	}
}

func TestAChainedPlanKeepsTheStartupTransport(t *testing.T) {
	e := boardEnv(t)
	e.harnesses = allHarnesses(interactiveConfig(true))
	chosen := chosenRun{
		agent:       loop.Agent{Harness: e.harnesses.Get("claude"), Model: "opus", Effort: "high"},
		interactive: true,
	}
	next := plan.Parse("---\nagent: opencode\n---\n", "docs/plans/PASS_FIXES.md")
	chained, err := applyPlanSettings(e, next, chosen)
	if err != nil {
		t.Fatal(err)
	}
	if chained.agent.Harness.Name() != "opencode" {
		t.Fatalf("the chained plan drives %s, want its own opencode", chained.agent.Harness.Name())
	}
	if !chained.interactive || !interactiveHarness(t, e.harnesses.Get("claude")).Interactive {
		t.Fatal("the chained plan lost the startup transport")
	}
	if got := overChosen(e, chained, control.Settings{}); !got.interactive {
		t.Fatal("an adjusted chain lost the startup transport")
	}
}

func TestDetachedLaunchReconstructsTheTransport(t *testing.T) {
	for _, want := range []bool{true, false} {
		e := mainRepo(t)
		parent := newRun(e)
		if err := parent.ParseFlags([]string{"--claude-interactive=false"}); err != nil {
			t.Fatal(err)
		}
		pick := chosenForLaunch(e)
		pick.interactive = want
		args := launchArgs(parent, &runFlags{}, planAt(t, "docs/plans/PASS_REVIEW.md"), pick)

		child := newRun(e)
		if err := child.ParseFlags(args[1:]); err != nil {
			t.Fatalf("launched arguments %v: %v", args, err)
		}
		got, err := child.Flags().GetBool(claudeInteractiveFlag)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("the launched run starts with interactive=%v, want %v", got, want)
		}
	}
}

func TestALandingGivenAnyRepairFlagDoesNotAsk(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--agent", "claude"}, true},
		{[]string{"--agent", "claude", "--model", "opus", "--effort", "high"}, true},
		{[]string{"--budget", "0"}, true},
	} {
		cmd, _ := landCommandFor(t, tc.args...)
		given := map[string]bool{}
		for _, name := range []string{"agent", "model", "effort", "budget"} {
			given[name] = cmd.Flags().Changed(name)
		}
		if got := landerGiven(given); got != tc.want {
			t.Fatalf("%v: a repair flag given is %v, want %v", tc.args, got, tc.want)
		}
	}
}
