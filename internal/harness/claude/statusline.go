package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Torwalt/ploopy/internal/harness"
)

// StatuslineCommandEnv carries the author's own status line command to the
// wrapper ploopy installs. The command is data, never spliced into a shell
// command built by the adapter.
const StatuslineCommandEnv = "PLOOPY_STATUSLINE_COMMAND"

const (
	statuslineReadLimit   = 4 << 20
	statuslineOutputLimit = 64 << 10
)

// statuslineUserTimeout bounds the author's status line. Claude Code runs a
// status line at every turn; a command that hangs must not hold the turn open.
var statuslineUserTimeout = 2 * time.Second

// statuslineSetting mirrors the supported `statusLine` settings object. The
// fields other than the command are kept so composing the collector does not
// change how the author's line renders.
type statuslineSetting struct {
	Type                 string `json:"type"`
	Command              string `json:"command"`
	Padding              *int   `json:"padding,omitempty"`
	RefreshInterval      *int   `json:"refreshInterval,omitempty"`
	HideVimModeIndicator *bool  `json:"hideVimModeIndicator,omitempty"`
}

// statuslineInput is the native observation Claude Code writes to a status line
// command. Token counts are not here; they are read from the transcript. The
// rate limits are percentages of a subscription's windows.
type statuslineInput struct {
	SessionID string `json:"session_id"`
	Cost      *struct {
		TotalCostUSD *float64 `json:"total_cost_usd"`
	} `json:"cost"`
	RateLimits *struct {
		FiveHour   *statuslineWindow `json:"five_hour"`
		SevenDay   *statuslineWindow `json:"seven_day"`
		SpendLimit *statuslineWindow `json:"spend_limit"`
	} `json:"rate_limits"`
}

type statuslineWindow struct {
	UsedPercentage *float64      `json:"used_percentage"`
	ResetsAt       *epochSeconds `json:"resets_at"`
}

// Status is one statusline observation: the native estimated dollars and the
// subscription windows, kept apart from the transcript's token counts.
// Unreadable marks a document that could not be decoded; the private token
// still ties it to this session, so a cap can see that its telemetry broke.
type Status struct {
	At         time.Time
	SessionID  string
	CostUSD    float64
	HasCost    bool
	Budget     *harness.Budget
	Unreadable bool
}

// decodeStatus turns one native statusline document into an observation. A
// document without a session cannot be told apart from another session's, so
// it is refused.
func decodeStatus(raw []byte, at time.Time) (Status, error) {
	var input statuslineInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return Status{}, err
	}
	if strings.TrimSpace(input.SessionID) == "" {
		return Status{}, errors.New("the status line named no session")
	}
	status := Status{At: at, SessionID: input.SessionID}
	if input.Cost != nil && input.Cost.TotalCostUSD != nil {
		status.CostUSD = *input.Cost.TotalCostUSD
		status.HasCost = true
	}
	if budget := input.budget(at); budget != nil {
		status.Budget = budget
	}
	return status, nil
}

// budget is the subscription's windows when both are present. Percentages are
// Claude Code's, converted to the share the rest of ploopy uses.
func (input statuslineInput) budget(at time.Time) *harness.Budget {
	if input.RateLimits == nil || input.RateLimits.FiveHour == nil || input.RateLimits.SevenDay == nil {
		return nil
	}
	session, weekly := input.RateLimits.FiveHour, input.RateLimits.SevenDay
	if session.UsedPercentage == nil || weekly.UsedPercentage == nil {
		return nil
	}
	return &harness.Budget{
		At:      at,
		Session: allowance(session, harness.SessionWindow),
		Weekly:  allowance(weekly, harness.WeeklyWindow),
	}
}

func allowance(window *statuslineWindow, length time.Duration) harness.Allowance {
	value := harness.Allowance{Used: *window.UsedPercentage / 100, Length: length}
	if window.ResetsAt != nil && *window.ResetsAt > 0 {
		value.ResetAt = time.Unix(int64(*window.ResetsAt), 0)
	}
	return value
}

// epochSeconds accepts the number Claude Code sends, and a timestamp string
// older or newer builds may use. A missing or null time stays zero: unknown.
type epochSeconds int64

func (value *epochSeconds) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*value = 0
		return nil
	}
	var number float64
	if err := json.Unmarshal(data, &number); err == nil {
		*value = epochSeconds(int64(number))
		return nil
	}
	var textValue string
	if err := json.Unmarshal(data, &textValue); err == nil {
		if parsed, err := time.Parse(time.RFC3339, textValue); err == nil {
			*value = epochSeconds(parsed.Unix())
			return nil
		}
		if seconds, err := strconv.ParseFloat(textValue, 64); err == nil {
			*value = epochSeconds(int64(seconds))
			return nil
		}
	}
	return fmt.Errorf("resets_at %s is not a time", text)
}

// existingStatusline is the author's status line in the settings Claude Code
// reads for this checkout, or nil. It never rewrites a settings file.
func existingStatusline(dir string) (*statuslineSetting, error) {
	for _, path := range statuslineSettingPaths(dir) {
		setting, err := readStatuslineSetting(path)
		if err != nil {
			return nil, err
		}
		if setting != nil {
			return setting, nil
		}
	}
	return nil, nil
}

func statuslineSettingPaths(dir string) []string {
	paths := []string{
		filepath.Join(dir, ".claude", "settings.local.json"),
		filepath.Join(dir, ".claude", "settings.json"),
	}
	if configDir := os.Getenv("CLAUDE_CONFIG_DIR"); configDir != "" {
		paths = append(paths, filepath.Join(configDir, "settings.json"))
	} else if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".claude", "settings.json"))
	}
	return paths
}

func readStatuslineSetting(path string) (*statuslineSetting, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude: reading %s to preserve its status line: %w", path, err)
	}
	var document struct {
		StatusLine *statuslineSetting `json:"statusLine"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("claude: reading %s to preserve its status line: %w", path, err)
	}
	if document.StatusLine == nil || document.StatusLine.Type != "command" ||
		strings.TrimSpace(document.StatusLine.Command) == "" {
		return nil, nil
	}
	return document.StatusLine, nil
}

// managedStatusline is the machine's policy status line. It is not the
// author's to replace, and it takes precedence over the adapter's own, so a
// requested cap cannot rely on telemetry when it is set.
func managedStatusline() (*statuslineSetting, error) {
	paths, err := managedStatuslinePaths()
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		setting, err := readStatuslineSetting(path)
		if err != nil {
			return nil, err
		}
		if setting != nil {
			return setting, nil
		}
	}
	return nil, nil
}

// managedStatuslinePaths is the managed settings file plus every drop-in the
// installed CLI merges into the same policy tier. The drop-ins win over
// --settings just as the managed file does, so a status line there is managed.
func managedStatuslinePaths() ([]string, error) {
	var base string
	if path := os.Getenv("CLAUDE_CODE_MANAGED_SETTINGS_PATH"); path != "" {
		base = path
	} else {
		switch runtime.GOOS {
		case "darwin":
			base = "/Library/Application Support/ClaudeCode/managed-settings.json"
		default:
			base = "/etc/claude-code/managed-settings.json"
		}
	}
	paths := []string{base}
	dropInDir := filepath.Join(filepath.Dir(base), "managed-settings.d")
	entries, err := os.ReadDir(dropInDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("claude: reading %s for a managed status line: %w", dropInDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		paths = append(paths, filepath.Join(dropInDir, name))
	}
	return paths, nil
}

// RunStatusline is what `ploopy statusline` runs. It forwards the native
// observation, then renders the author's own line, if one was configured. A
// slow or broken user command is bounded and cannot hold Claude's turn open.
func RunStatusline(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(stdin, statuslineReadLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > statuslineReadLimit {
		return errors.New("claude statusline: the observation is too large")
	}
	var forwardErr error
	if endpoint, token := os.Getenv(HookEndpointEnv), os.Getenv(HookTokenEnv); endpoint != "" && token != "" {
		forwardErr = ForwardStatus(endpoint, token, raw)
	}
	if command := strings.TrimSpace(os.Getenv(StatuslineCommandEnv)); command != "" {
		if output := runStatuslineUserCommand(ctx, command, raw); len(output) > 0 {
			_, _ = stdout.Write(output)
		}
	}
	return forwardErr
}

func runStatuslineUserCommand(ctx context.Context, command string, input []byte) []byte {
	ctx, cancel := context.WithTimeout(ctx, statuslineUserTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Stdin = bytes.NewReader(input)
	var output cappedBuffer
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 250 * time.Millisecond
	_ = cmd.Run()
	return output.Bytes()
}

type cappedBuffer struct {
	buffer bytes.Buffer
}

func (buffer *cappedBuffer) Write(data []byte) (int, error) {
	if left := statuslineOutputLimit - buffer.buffer.Len(); left > 0 {
		if len(data) > left {
			data = data[:left]
		}
		_, _ = buffer.buffer.Write(data)
	}
	return len(data), nil
}

func (buffer *cappedBuffer) Bytes() []byte { return buffer.buffer.Bytes() }

// recordStatus validates and keeps one statusline observation. It returns
// whether the event belonged to this session.
func (c *HookCollector) recordStatus(raw json.RawMessage) bool {
	status, err := decodeStatus(raw, time.Now())
	if err != nil {
		c.note("a status line event was refused: " + err.Error())
		// The token is private to this session, so even an undecodable
		// observation says this session's cost telemetry has gone bad.
		status = Status{At: time.Now(), SessionID: c.options.SessionID, Unreadable: true}
	} else if status.SessionID != c.options.SessionID {
		c.note("a status line for another session was refused")
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.statusPending = append(c.statusPending, status)
	if c.statusLog != nil {
		record, err := json.Marshal(struct {
			At     time.Time       `json:"at"`
			Status json.RawMessage `json:"status"`
		}{time.Now().UTC(), raw})
		if err != nil {
			c.noteLocked("a status line could not be encoded for its log: " + err.Error())
		} else if _, err := c.statusLog.Write(append(record, '\n')); err != nil {
			c.noteLocked("a status line could not be written to its log: " + err.Error())
		}
	}
	c.signalStatus()
	return true
}

// NextStatus returns the next unread statusline observation. A single consumer
// at a time is expected, as with Next.
func (c *HookCollector) NextStatus(ctx context.Context) (Status, bool) {
	for {
		c.mu.Lock()
		if len(c.statusPending) > 0 {
			status := c.statusPending[0]
			c.statusPending = c.statusPending[1:]
			c.mu.Unlock()
			return status, true
		}
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return Status{}, false
		}
		select {
		case <-ctx.Done():
			return Status{}, false
		case <-c.statusWake:
		}
	}
}
