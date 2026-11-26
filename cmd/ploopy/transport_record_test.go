package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
	"github.com/Torwalt/ploopy/internal/history"
	"github.com/Torwalt/ploopy/internal/stats"
)

func TestHistoryNamesTheTransportsEachAgentUsed(t *testing.T) {
	e, _ := worktreeRepo(t, nil)
	e.harnesses = nil
	path := historyPath(context.Background(), e.root)
	started := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	for _, r := range []history.Record{
		{Plan: "PASS", Branch: "pass", Run: "r1", Unit: "1.1", Stem: "1.1-0",
			Agent: "claude sonnet high", Harness: "claude", Verdict: "landed",
			Transport: harness.TransportPrint, Started: started},
		{Plan: "PASS", Branch: "pass", Run: "r1", Unit: "1.2", Stem: "1.2-0",
			Agent: "claude sonnet high", Harness: "claude", Verdict: "landed",
			Transport: harness.TransportInteractive, Started: started.Add(time.Hour)},
		{Plan: "PASS", Branch: "pass", Run: "r1", Unit: "1.3", Stem: "1.3-0",
			Agent: "opencode deepseek/deepseek-flash high", Harness: "opencode",
			Verdict: "landed", Started: started.Add(2 * time.Hour)},
	} {
		if err := history.Append(path, r); err != nil {
			t.Fatal(err)
		}
	}

	out, err := captureStdout(t, func() error {
		return showHistory(context.Background(), e, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "claude sonnet high") || !strings.Contains(out, "(print 1, interactive 1)") {
		t.Fatalf("history does not name both Claude transports:\n%s", out)
	}
	if !strings.Contains(out, "opencode deepseek/deepseek-flash high") {
		t.Fatalf("history lost the other harness:\n%s", out)
	}
	if strings.Contains(out, "opencode deepseek/deepseek-flash high  (") {
		t.Fatalf("a harness with no transport was annotated:\n%s", out)
	}
}

func TestReplayNamesTheRecordedTransport(t *testing.T) {
	state := `{"units": {"1.1": {"status": "landed", "outcome": "done", ` +
		`"date": "2026-10-14T10:00:00Z", "agent": "claude sonnet high", ` +
		`"harness": "claude", "session_id": "abc"}}}` + "\n"
	e, tree := worktreeRepo(t, map[string]string{"docs/plans/PASS.state.json": state})
	if err := stats.Append(stats.Dir(tree, "PASS"), stats.Record{
		Kind: "session", Unit: "1.1", Agent: "claude sonnet high",
		Transport: harness.TransportInteractive, Verdict: "landed",
	}); err != nil {
		t.Fatal(err)
	}

	cmd := newReplay(e)
	cmd.SetArgs([]string{"PASS", "1.1"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	out, err := captureStdout(t, func() error {
		return cmd.ExecuteContext(context.Background())
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agent    claude sonnet high") ||
		!strings.Contains(out, "transport interactive") {
		t.Fatalf("replay does not name the recorded transport:\n%s", out)
	}
}
