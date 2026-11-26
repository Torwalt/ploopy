package stats

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
	"github.com/Torwalt/ploopy/internal/plan"
	"github.com/Torwalt/ploopy/internal/state"
)

const twoStages = `# Pass

## Stage 1 — Kernel

### 1.1 The refill kernel

**Goal:** g.

**Done when:** d.

### 1.2 Circles refill in fifths

**Goal:** g.

**Done when:** d.

## Stage 2 — Callers

### 2.1 The Director buys Drafts

**Goal:** g.

**Done when:** d.

### 2.2 Not yet

**Goal:** g.

**Done when:** d.
`

func fixture() (*plan.Plan, *state.State) {
	p := plan.Parse(twoStages, "docs/plans/PASS.md")
	s := &state.State{Units: map[string]*state.Entry{
		"1.1": {Status: state.Landed, Outcome: "done", Attempts: 1, ElapsedS: 300, SessionS: 240, VerifyS: 7, TestS: 60,
			CostUSD: 0.03, Harness: "opencode", Agent: "opencode deepseek/deepseek-flash high",
			Tokens: &harness.Tokens{Input: 70_000, CacheRead: 1_700_000, Output: 6_000, Reasoning: 19_000}},
		"1.2": {Status: state.Landed, Outcome: "done", Attempts: 2, ElapsedS: 1500, SessionS: 1300, VerifyS: 14, TestS: 150,
			CostUSD: 0.17, Harness: "opencode", Agent: "opencode deepseek/deepseek-flash high",
			Notes: []string{"`just verify` failed once and passed on a rerun"}},
		"2.1": {Status: state.Blocked, Outcome: "blocked", Attempts: 1, ElapsedS: 600, SessionS: 580, CostUSD: 0.4,
			Harness: "claude", Agent: "claude sonnet high", Reason: "the Director has no budget to buy with"},
	}}
	return p, s
}

func TestTheReportSaysWhatThePlanTook(t *testing.T) {
	p, s := fixture()
	at := time.Date(2026, 10, 4, 22, 0, 0, 0, time.UTC)
	records := []Record{
		{Kind: "wait", Reason: "peak", Seconds: 5400},
		{Kind: "session", Unit: "1.1", Agent: "opencode deepseek/deepseek-flash high", Verdict: "landed", CostUSD: 0.03},
		{Kind: "check", Unit: "1.1", Reason: "verify", Seconds: 7},
		{Kind: "check", Unit: "1.1", Reason: "test", Seconds: 60},
		{Kind: "tool", Unit: "1.1", Tool: "bash", Command: "just test", Seconds: 61},
		{Kind: "tool", Unit: "1.1", Tool: "read", Command: "src/a.odin", Seconds: 0.01},
		{Kind: "session", Unit: "1.2", Agent: "opencode deepseek/deepseek-flash high", Verdict: "failed",
			Reason: "the working tree is dirty after the session", CostUSD: 0.07},
		{Kind: "check", Unit: "1.2", Reason: "verify", Seconds: 7},
		{Kind: "session", Unit: "1.2", Agent: "opencode deepseek/deepseek-flash high", Verdict: "landed", CostUSD: 0.10},
		{Kind: "check", Unit: "1.2", Reason: "verify", Seconds: 7},
		{Kind: "check", Unit: "1.2", Reason: "test", Seconds: 70},
		{Kind: "check", Unit: "1.2", Reason: "test", Seconds: 80},
		{Kind: "tool", Unit: "1.2", Tool: "bash", Command: "just test", Seconds: 95},
		{Kind: "session", Unit: "2.1", Agent: "claude sonnet high", Verdict: "blocked", CostUSD: 0.4},
		{Kind: "check", Unit: "2.1", Reason: "test", Seconds: 90},
		{Kind: "run", Started: at, Seconds: 9000, Verdict: "failed"},
	}

	text := Report(p, s, records, nil)
	t.Log("\n" + text)
	for _, want := range []string{
		"ploopy report: PASS",
		"2 of 4 landed · 1 blocked · 1 pending · 1 run(s) · 2h30m wall clock · ≈$0.60",
		"Waits     peak 1h30m",
		"Sessions  4 · 2 landed · 1 failed · 1 blocked",
		"opencode deepseek/deepseek-flash high  3 session(s)  $0.20",
		"claude sonnet high  1 session(s)  ≈$0.40",
		"1.8M read, 96% from cache · 25k written",
		"1 Kernel", "2 Callers",
		"1.2 Circles refill in fifths",
		"failed once and passed on a rerun in 1.2",
		"slowed down 50%",
		"just test", "1m35s",
		"1.2 failed: the working tree is dirty after the session",
		"2.1 blocked: the Director has no budget to buy with",
		"API-price equivalent",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "src/a.odin") {
		t.Fatal("a call that took no time is listed among the slowest")
	}
	if strings.Contains(text, "No stats log") {
		t.Fatal("the report says the log is gone while it has one")
	}
}

func TestThePingsAreShownApartAndLeaveTheCacheShareAlone(t *testing.T) {
	p, s := fixture()
	records := []Record{
		{Kind: "session", Unit: "1.1", Agent: "claude sonnet high", Verdict: "landed", Pings: 2,
			PingTokens: &harness.Tokens{CacheRead: 40_000}},
		{Kind: "session", Unit: "1.2", Agent: "claude sonnet high", Verdict: "landed", Pings: 1,
			PingTokens: &harness.Tokens{CacheRead: 20_000}},
	}
	text := Report(p, s, records, nil)
	for _, want := range []string{
		"Pings     3 to keep the cache warm · ≈60k read (estimated",
		"1.8M read, 96% from cache · 25k written",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}

	if text := Report(p, s, []Record{{Kind: "session", Unit: "1.1", Verdict: "landed"}}, nil); strings.Contains(text, "Pings") {
		t.Fatalf("the report mentions pings nobody sent:\n%s", text)
	}
}

func TestARecordWithoutPingsSerializesAsBefore(t *testing.T) {
	line, err := json.Marshal(Record{Kind: "session", Run: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(line), "ping") {
		t.Fatalf("record %s", line)
	}
}

func TestTheReportListsEveryRescue(t *testing.T) {
	p, s := fixture()
	s.Entry("1.1").Rescues = []state.Rescue{{
		Trigger: "failed", Verdict: "retry", Agent: "claude opus high",
		Reason: "the provider returned an empty completion",
		Report: "## Diagnosis\n\nThe provider stalled.\n\n## Next attempt\n\nTry again.\n",
	}}
	s.Entry("1.2").Rescues = []state.Rescue{{
		Trigger: "blocked", Verdict: "decided", Agent: "claude opus high",
		Reason: "use the existing clock",
		Report: "## Diagnosis\n\nThe work order leaves the clock open.\n\n" +
			"## Decisions\n\nUse the repository's existing clock, not a new one.\n\n" +
			"## Next attempt\n\nWire the existing clock.\n",
	}}

	text := Report(p, s, nil, nil)
	t.Log("\n" + text)
	for _, want := range []string{
		"Rescued",
		"1.1   failed → retry: the provider returned an empty completion",
		"1.2   blocked → decided: use the existing clock",
		"Use the repository's existing clock, not a new one.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "Rescued") < strings.Index(text, "What went wrong") {
		t.Fatalf("the rescues come before what went wrong:\n%s", text)
	}
}

func TestTheReportShowsStoredDecisionsPastTheCut(t *testing.T) {
	p, s := fixture()
	decisions := "Use the repository's existing clock, not a new one.\nRecord it in the handover."
	s.Entry("1.2").Rescues = []state.Rescue{{
		Trigger: "blocked", Verdict: "decided", Agent: "claude opus high",
		Reason:    "use the existing clock",
		Report:    ("## Diagnosis\n\n" + strings.Repeat("diagnosis line\n", 400))[:4000],
		Decisions: decisions,
	}}

	text := Report(p, s, nil, nil)
	t.Log("\n" + text)
	for _, want := range []string{
		"1.2   blocked → decided: use the existing clock",
		"Use the repository's existing clock, not a new one.",
		"Record it in the handover.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}
}

// Once the checkout's .ploopy/ is gone, the state file still tells most of it.
func TestWithoutTheLogTheStateFileTellsIt(t *testing.T) {
	p, s := fixture()

	text := Report(p, s, nil, nil)
	t.Log("\n" + text)
	for _, want := range []string{
		"2 of 4 landed", "≈$0.60", "Time      35m20s in sessions · 3m51s in checks",
		"opencode deepseek/deepseek-flash high  2 unit(s)  $0.20", "Slowest units", "No stats log",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}
}

func TestATrendNeedsEnoughRuns(t *testing.T) {
	for values, want := range map[*[]float64]string{
		{7, 7, 7, 7, 7, 7}:       "steady",
		{60, 60, 80, 90, 95, 99}: "slowed down 62%",
		{90, 90, 60, 50, 45, 45}: "sped up 50%",
		{7, 9}:                   "",
	} {
		if got := trend(*values); got != want {
			t.Fatalf("trend(%v) = %q, want %q", *values, got, want)
		}
	}
	if line := sparkline([]float64{1, 2, 3, 4, 5, 6, 7, 8}); line != "▁▂▃▄▅▆▇█" {
		t.Fatalf("sparkline %q", line)
	}
}

func TestTheReportSaysWhatEachUsageWindowBought(t *testing.T) {
	p, s := fixture()
	reset := time.Date(2026, 10, 16, 2, 0, 0, 0, time.Local)
	spent := func(used float64) *harness.Budget {
		return &harness.Budget{
			Session: harness.Allowance{Used: used, ResetAt: reset},
			Weekly:  harness.Allowance{Used: 0.6, ResetAt: reset.Add(96 * time.Hour)},
		}
	}
	records := []Record{
		{Kind: "session", Unit: "1.1", Agent: "claude sonnet high", Verdict: "landed", CostUSD: 2, Budget: spent(0.4)},
		{Kind: "session", Unit: "1.2", Agent: "claude sonnet high", Verdict: "limit", CostUSD: 1.5, Budget: spent(1),
			Degraded: []string{"the result reported no cost"}},
	}
	text := Report(p, s, records, nil)
	for _, want := range []string{
		"Usage windows", "claude, resets " + reset.Format("Mon 15:04"), "100%", "60%",
		"1.2 adapter degraded: the result reported no cost", "totals are lower bounds",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report lacks %q:\n%s", want, text)
		}
	}
}

// A session's transport is named where its agent is identified, without
// splitting the agent into separate groups.
func TestTheReportNamesEachAgentsTransports(t *testing.T) {
	p, s := fixture()
	records := []Record{
		{Kind: "session", Unit: "1.1", Agent: "claude sonnet high", Verdict: "landed",
			Transport: harness.TransportPrint},
		{Kind: "session", Unit: "1.2", Agent: "claude sonnet high", Verdict: "landed",
			Transport: harness.TransportInteractive},
		{Kind: "session", Unit: "2.1", Agent: "opencode deepseek/deepseek-flash high", Verdict: "landed"},
	}

	text := Report(p, s, records, nil)
	for _, want := range []string{
		"claude sonnet high  2 session(s)  (print 1, interactive 1)",
		"opencode deepseek/deepseek-flash high  1 session(s)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "opencode deepseek/deepseek-flash high  1 session(s)  (") {
		t.Fatalf("a harness with no transport was annotated:\n%s", text)
	}
}

func TestARecordWithoutTransportSerializesAsBefore(t *testing.T) {
	line, err := json.Marshal(Record{Kind: "session", Run: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(line), "transport") {
		t.Fatalf("record %s", line)
	}
}

func TestTheLogRoundTripsTheTransport(t *testing.T) {
	dir := t.TempDir()
	records := []Record{
		{Kind: "session", Run: "r", Unit: "1.1", Agent: "claude sonnet high",
			Transport: harness.TransportPrint},
		{Kind: "session", Run: "r", Unit: "1.2", Agent: "claude sonnet high",
			Transport: harness.TransportInteractive},
		{Kind: "session", Run: "r", Unit: "1.3", Agent: "opencode deepseek/deepseek-flash high"},
	}
	for _, r := range records {
		if err := Append(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(dir)
	if err != nil || len(loaded) != 3 {
		t.Fatalf("records %+v, error %v", loaded, err)
	}
	if loaded[0].Transport != harness.TransportPrint ||
		loaded[1].Transport != harness.TransportInteractive ||
		loaded[2].Transport != "" {
		t.Fatalf("transports %q, %q, %q", loaded[0].Transport, loaded[1].Transport, loaded[2].Transport)
	}
}

func TestALogWithoutTransportStillLoads(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(logPath(dir), []byte(`{"kind":"session","run":"r"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("records %+v, error %v", loaded, err)
	}
	if loaded[0].Transport != "" {
		t.Fatalf("an old record gained transport %q", loaded[0].Transport)
	}
}
