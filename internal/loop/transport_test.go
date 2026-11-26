package loop

import (
	"context"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
	"github.com/Torwalt/ploopy/internal/harness/fake"
	"github.com/Torwalt/ploopy/internal/history"
)

func historyTransport(t *testing.T, f *fixture, test func(history.Record) bool) string {
	t.Helper()
	records, err := history.Load(f.opts.History)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if test(r) {
			return r.Transport
		}
	}
	t.Fatal("no matching history record")
	return ""
}

func TestASessionLimitRecordKeepsItsTransport(t *testing.T) {
	f := setup(t, twoUnits,
		fake.Step{Outcome: harness.Outcome{Transport: harness.TransportInteractive,
			RateLimit: &harness.RateLimit{Reason: "usage limit"}}},
		fake.Step{Do: commits("one.go", "first"), Outcome: done()},
		fake.Step{Do: commits("two.go", "second"), Outcome: done()},
	)
	f.opts.Retries = 0
	f.opts.LimitWait = time.Minute
	f.opts.History = history.Path(t.TempDir())

	if result := f.run(); result.Status != "done" {
		t.Fatalf("run %+v", result)
	}

	found := false
	for _, r := range f.records() {
		if r.Kind == "session" && r.Verdict == "limit" {
			found = true
			if r.Transport != harness.TransportInteractive {
				t.Fatalf("limit record transport %q", r.Transport)
			}
		}
	}
	if !found {
		t.Fatal("no limit session record")
	}
	if got := historyTransport(t, f, func(r history.Record) bool {
		return r.Unit == "1.1" && r.Verdict == "limit"
	}); got != harness.TransportInteractive {
		t.Fatalf("limit history transport %q", got)
	}
}

func TestAnInterruptedSessionRecordKeepsItsTransport(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f := setup(t, twoUnits,
		fake.Step{Do: func(dir string) error {
			stop()
			return leaves("half.go")(dir)
		}, Outcome: harness.Outcome{Transport: harness.TransportPrint, Exit: -1}},
		fake.Step{Do: commits("one.go", "first"), Outcome: done()},
	)
	f.opts.Retries = 0
	f.opts.History = history.Path(t.TempDir())

	f.runUntilStopped(ctx)

	found := false
	for _, r := range f.records() {
		if r.Kind == "session" && r.Verdict == "interrupted" {
			found = true
			if r.Transport != harness.TransportPrint {
				t.Fatalf("interrupted record transport %q", r.Transport)
			}
		}
	}
	if !found {
		t.Fatal("no interrupted session record")
	}
	if got := historyTransport(t, f, func(r history.Record) bool {
		return r.Unit == "1.1" && r.Verdict == "interrupted"
	}); got != harness.TransportPrint {
		t.Fatalf("interrupted history transport %q", got)
	}
}

func TestARescueRecordKeepsItsTransport(t *testing.T) {
	f := setup(t, twoUnits,
		fake.Step{Outcome: done()}, // DONE without a commit fails the unit
		fake.Step{Do: commits("one.go", "first"), Outcome: done()},
		fake.Step{Do: commits("two.go", "second"), Outcome: done()},
	)
	f.opts.Retries = 0
	f.opts.History = history.Path(t.TempDir())
	rescuer(t, f, fake.Step{
		Do: rescue("1.1", 1, rescueReport("the provider returned an empty completion",
			"", "retry after the provider settles", "")),
		Outcome: harness.Outcome{Marker: harness.Retry, Transport: harness.TransportInteractive},
	})

	if result := f.run(); result.Status != "done" {
		t.Fatalf("run %+v", result)
	}

	found := false
	for _, r := range f.records() {
		if r.Kind == "session" && r.Role == "rescue" {
			found = true
			if r.Transport != harness.TransportInteractive {
				t.Fatalf("rescue record transport %q", r.Transport)
			}
		}
	}
	if !found {
		t.Fatal("no rescue session record")
	}
	if got := historyTransport(t, f, func(r history.Record) bool { return r.Role == "rescue" }); got != harness.TransportInteractive {
		t.Fatalf("rescue history transport %q", got)
	}
}
