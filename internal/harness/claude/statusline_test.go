package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
)

func TestStatuslineKeepsCostAndWindowsApart(t *testing.T) {
	at := time.Unix(1792000000, 0)
	status, err := decodeStatus([]byte(`{
		"session_id":"s",
		"cost":{"total_cost_usd":1.25},
		"rate_limits":{
			"five_hour":{"used_percentage":59.5,"resets_at":1792066200},
			"seven_day":{"used_percentage":40,"resets_at":1792504800}
		}
	}`), at)
	if err != nil {
		t.Fatal(err)
	}
	if !status.HasCost || status.CostUSD != 1.25 {
		t.Fatalf("cost %+v", status)
	}
	if status.Budget == nil {
		t.Fatal("the windows were lost")
	}
	if !almost(status.Budget.Session.Used, 0.595) || !almost(status.Budget.Weekly.Used, 0.40) {
		t.Fatalf("windows %+v", status.Budget)
	}
	if !status.Budget.Session.ResetAt.Equal(time.Unix(1792066200, 0)) ||
		!status.Budget.Weekly.ResetAt.Equal(time.Unix(1792504800, 0)) ||
		!status.Budget.At.Equal(at) {
		t.Fatalf("times %+v", status.Budget)
	}
	if status.Budget.Session.Length != harness.SessionWindow || status.Budget.Weekly.Length != harness.WeeklyWindow {
		t.Fatalf("lengths %+v", status.Budget)
	}
}

func TestStatuslineWithoutCostDoesNotInventZero(t *testing.T) {
	status, err := decodeStatus([]byte(`{
		"session_id":"s",
		"rate_limits":{
			"five_hour":{"used_percentage":10},
			"seven_day":{"used_percentage":2}
		}
	}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status.HasCost {
		t.Fatal("an absent cost became a zero-dollar estimate")
	}
	if status.Budget == nil || !status.Budget.Session.ResetAt.IsZero() || !status.Budget.Weekly.ResetAt.IsZero() {
		t.Fatalf("an absent reset was not left unknown: %+v", status.Budget)
	}
}

func TestTheFirstPostRequestSampleIsNotABeforeWindow(t *testing.T) {
	first := &harness.Budget{Session: harness.Allowance{Used: 0.1}, Weekly: harness.Allowance{Used: 0.2}}
	second := &harness.Budget{Session: harness.Allowance{Used: 0.3}, Weekly: harness.Allowance{Used: 0.4}}
	third := &harness.Budget{Session: harness.Allowance{Used: 0.5}, Weekly: harness.Allowance{Used: 0.6}}

	withBaseline := &interactiveSession{events: make(chan harness.Event, 4), runCtx: context.Background()}
	withBaseline.applyStatus(Status{Budget: first})
	withBaseline.mu.Lock()
	withBaseline.accepted = true
	withBaseline.mu.Unlock()
	withBaseline.applyStatus(Status{Budget: second})
	if withBaseline.statusBefore != first || withBaseline.statusBudget != second {
		t.Fatalf("before %+v after %+v", withBaseline.statusBefore, withBaseline.statusBudget)
	}

	withoutBaseline := &interactiveSession{events: make(chan harness.Event, 4), runCtx: context.Background()}
	withoutBaseline.mu.Lock()
	withoutBaseline.accepted = true
	withoutBaseline.mu.Unlock()
	withoutBaseline.applyStatus(Status{Budget: third})
	if withoutBaseline.statusBefore != nil || withoutBaseline.statusBudget != third {
		t.Fatalf("a post-request sample became a baseline: before %+v after %+v",
			withoutBaseline.statusBefore, withoutBaseline.statusBudget)
	}
}

func TestStatuslineRefusesAnotherSessionsObservation(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	raw := []byte(`{"session_id":"session-2","cost":{"total_cost_usd":1}}`)
	if err := ForwardStatus(collector.Socket(), collector.token, raw); err == nil {
		t.Fatal("another session's status line was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, ok := collector.NextStatus(ctx); ok {
		t.Fatal("another session's status line reached the session")
	}
}

func TestStatuslineIsLoggedBesideTheHooks(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "session.hooks.jsonl")
	collector := newCollector(t, "session-1", logPath)
	raw := []byte(`{"session_id":"session-1","cost":{"total_cost_usd":0.5}}`)
	if err := ForwardStatus(collector.Socket(), collector.token, raw); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(statusLogPath(logPath))
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		At     time.Time       `json:"at"`
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &record); err != nil {
		t.Fatalf("status log %q: %v", data, err)
	}
	if record.At.IsZero() || !bytes.Contains(record.Status, []byte(`"total_cost_usd"`)) {
		t.Fatalf("status log %+v", record)
	}
}

func TestRunStatuslineForwardsAndRendersTheAuthorCommand(t *testing.T) {
	collector := newCollector(t, "session-1", "")
	t.Setenv(HookEndpointEnv, collector.Socket())
	t.Setenv(HookTokenEnv, collector.token)
	t.Setenv(StatuslineCommandEnv, "printf 'author status'")

	input := []byte(`{"session_id":"session-1","cost":{"total_cost_usd":0.75}}`)
	var output bytes.Buffer
	if err := RunStatusline(context.Background(), bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != "author status" {
		t.Fatalf("rendered %q", output.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, ok := collector.NextStatus(ctx)
	if !ok || !status.HasCost || status.CostUSD != 0.75 {
		t.Fatalf("status %+v ok %v", status, ok)
	}
}

func TestHungStatuslineCommandIsBounded(t *testing.T) {
	old := statuslineUserTimeout
	statuslineUserTimeout = 100 * time.Millisecond
	t.Cleanup(func() { statuslineUserTimeout = old })

	start := time.Now()
	output := runStatuslineUserCommand(context.Background(), "sleep 10", nil)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("a hung status line held the turn for %s", elapsed)
	}
	if len(output) != 0 {
		t.Fatalf("a hung status line rendered %q", output)
	}
}

func TestExistingStatuslineReadsTheAuthorSettings(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{"statusLine": map[string]any{
		"type": "command", "command": "author-line", "padding": 3, "refreshInterval": 5,
	}}
	encoded, _ := json.Marshal(settings)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", config)

	setting, err := existingStatusline(dir)
	if err != nil {
		t.Fatal(err)
	}
	if setting == nil || setting.Command != "author-line" || setting.Padding == nil || *setting.Padding != 3 ||
		setting.RefreshInterval == nil || *setting.RefreshInterval != 5 {
		t.Fatalf("setting %+v", setting)
	}
}

func TestStatuslineCapabilityRejectsAManagedStatusline(t *testing.T) {
	dir := t.TempDir()
	managed := filepath.Join(dir, "managed-settings.json")
	if err := os.WriteFile(managed, []byte(`{"statusLine":{"type":"command","command":"true"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH", managed)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "config"))

	if _, _, _, err := interactiveStatusline(harness.Spec{Dir: dir, MaxBudgetUSD: 1}); err == nil ||
		!strings.Contains(err.Error(), "spending cap") {
		t.Fatalf("cap error %v", err)
	}
	collector, user, note, err := interactiveStatusline(harness.Spec{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if collector != nil || user != nil || !strings.Contains(note, "managed status line") {
		t.Fatalf("managed status line was not left intact: collector %+v user %+v note %q", collector, user, note)
	}
}
