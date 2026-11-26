package claude

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TestedClaudeVersion is the Claude Code version whose native hooks and hook
// payloads ploopy was built and tested against. MinClaudeVersion is the oldest
// version accepted, so a CLI that cannot deliver the lifecycle events fails
// before a session starts rather than silently losing observations.
const (
	TestedClaudeVersion = "2.1.287"
	MinClaudeVersion    = TestedClaudeVersion
)

// The child's inherited environment names the private collector it forwards
// to. They are set only on the Claude process, so a hook cannot reach another
// worktree or plan.
const (
	HookEndpointEnv = "PLOOPY_HOOK_ENDPOINT"
	HookTokenEnv    = "PLOOPY_HOOK_TOKEN"
)

const (
	hookReadLimit   = 4 << 20
	hookReadTimeout = 5 * time.Second
)

// lifecycleHooks are the native events an interactive session reports. Stop
// means a turn ended, never that the repository says the unit landed.
var lifecycleHooks = []string{
	"SessionStart",
	"UserPromptSubmit",
	"Stop",
	"StopFailure",
	"SessionEnd",
}

var knownHooks = func() map[string]bool {
	known := make(map[string]bool, len(lifecycleHooks))
	for _, event := range lifecycleHooks {
		known[event] = true
	}
	return known
}()

// Hook is one native lifecycle observation. Fields a CLI version does not
// send stay empty, and fields ploopy does not understand are ignored.
type Hook struct {
	Event           string           `json:"hook_event_name"`
	SessionID       string           `json:"session_id"`
	TranscriptPath  string           `json:"transcript_path"`
	Cwd             string           `json:"cwd"`
	PromptID        string           `json:"prompt_id"`
	PermissionMode  string           `json:"permission_mode"`
	AgentID         string           `json:"agent_id"`
	AgentType       string           `json:"agent_type"`
	Source          string           `json:"source"`
	Prompt          string           `json:"prompt"`
	SessionTitle    string           `json:"session_title"`
	StopHookActive  bool             `json:"stop_hook_active"`
	LastAssistant   string           `json:"last_assistant_message"`
	Error           string           `json:"error"`
	ErrorDetails    json.RawMessage  `json:"error_details"`
	Reason          string           `json:"reason"`
	BackgroundTasks []BackgroundTask `json:"background_tasks"`
	SessionCrons    []SessionCron    `json:"session_crons"`
}

// BackgroundTask is native background work reported by a Stop hook.
type BackgroundTask struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Description string `json:"description"`
	Command     string `json:"command"`
	AgentType   string `json:"agent_type"`
	Server      string `json:"server"`
	Tool        string `json:"tool"`
	Name        string `json:"name"`
}

// SessionCron is a scheduled prompt that can resume a session.
type SessionCron struct {
	ID        string `json:"id"`
	Schedule  string `json:"schedule"`
	Recurring bool   `json:"recurring"`
	Prompt    string `json:"prompt"`
}

// HookOptions configure one session's collector. SessionID is the identity
// every accepted event must carry. LogPath, when set, is a durable JSONL file
// outside the temporary IPC directory.
type HookOptions struct {
	SessionID string
	LogPath   string
}

// HookCollector owns the private Unix socket a session's hook commands forward
// to. The listener is established before the Claude child starts. It never
// executes a tool call: it validates and keeps observations.
type HookCollector struct {
	options HookOptions
	dir     string
	socket  string
	token   string
	ln      net.Listener

	mu            sync.Mutex
	accepted      []Hook
	pending       []Hook
	statusPending []Status
	seen          map[[sha256.Size]byte]struct{}
	notes         []string
	closed        bool
	log           *os.File
	statusLog     *os.File

	wake       chan struct{}
	statusWake chan struct{}
	serveDone  chan struct{}
	conns      map[net.Conn]struct{}
	handlers   sync.WaitGroup
	closeOnce  sync.Once
}

// NewHookCollector creates the private IPC endpoint. Call Close when the child
// is gone; the temporary directory is removed then.
func NewHookCollector(options HookOptions) (*HookCollector, error) {
	if strings.TrimSpace(options.SessionID) == "" {
		return nil, errors.New("claude hooks need a session ID")
	}
	dir, err := hookTempDir()
	if err != nil {
		return nil, err
	}
	token, err := hookToken()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	c := &HookCollector{
		options:    options,
		dir:        dir,
		socket:     filepath.Join(dir, "s"),
		token:      token,
		seen:       map[[sha256.Size]byte]struct{}{},
		wake:       make(chan struct{}, 1),
		statusWake: make(chan struct{}, 1),
		serveDone:  make(chan struct{}),
		conns:      map[net.Conn]struct{}{},
	}
	if options.LogPath != "" {
		if err := os.MkdirAll(filepath.Dir(options.LogPath), 0o755); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		if c.log, err = os.OpenFile(options.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		// Statusline observations are a separate durable stream from the hooks,
		// so a reader of either never has to skip the other's records.
		if c.statusLog, err = os.OpenFile(statusLogPath(options.LogPath), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			c.log.Close()
			os.RemoveAll(dir)
			return nil, err
		}
	}
	c.ln, err = net.Listen("unix", c.socket)
	if err != nil {
		if c.log != nil {
			c.log.Close()
		}
		if c.statusLog != nil {
			c.statusLog.Close()
		}
		os.RemoveAll(dir)
		return nil, fmt.Errorf("claude hooks: %w", err)
	}
	go c.serve()
	return c, nil
}

// hookTempDir keeps the socket path short enough for the platform's Unix
// socket limit even when TMPDIR is deep, and private to this user.
func hookTempDir() (string, error) {
	for _, base := range []string{"", "/tmp"} {
		dir, err := os.MkdirTemp(base, "ploopy-hook-")
		if err != nil {
			continue
		}
		if len(filepath.Join(dir, "s")) < 100 {
			return dir, nil
		}
		os.RemoveAll(dir)
	}
	return "", errors.New("claude hooks: no temporary directory short enough for a Unix socket")
}

func hookToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// statusLogPath keeps the statusline observations beside the lifecycle events
// without mixing their record shapes.
func statusLogPath(hookLog string) string {
	return strings.TrimSuffix(hookLog, filepath.Ext(hookLog)) + ".status.jsonl"
}

// Env is what the Claude child inherits so its hook commands reach this
// collector.
func (c *HookCollector) Env() []string {
	return []string{
		HookEndpointEnv + "=" + c.socket,
		HookTokenEnv + "=" + c.token,
	}
}

// Socket is the private endpoint, for diagnostics.
func (c *HookCollector) Socket() string { return c.socket }

// Accepted is every distinct lifecycle event recorded so far, in arrival
// order.
func (c *HookCollector) Accepted() []Hook {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Hook(nil), c.accepted...)
}

// Notes are malformed or foreign observations that were refused, for the
// adapter to report as degradation.
func (c *HookCollector) Notes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.notes...)
}

// Next returns the next unread observation, or false once the collector is
// closed and drained. A single consumer at a time is expected.
func (c *HookCollector) Next(ctx context.Context) (Hook, bool) {
	for {
		c.mu.Lock()
		if len(c.pending) > 0 {
			hook := c.pending[0]
			c.pending = c.pending[1:]
			c.mu.Unlock()
			return hook, true
		}
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return Hook{}, false
		}
		select {
		case <-ctx.Done():
			return Hook{}, false
		case <-c.wake:
		}
	}
}

// Close stops accepting hooks, releases readers and removes the temporary
// socket directory. Calling it again does nothing.
func (c *HookCollector) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.log != nil {
			err = c.log.Close()
			c.log = nil
		}
		if c.statusLog != nil {
			if closeErr := c.statusLog.Close(); err == nil {
				err = closeErr
			}
			c.statusLog = nil
		}
		c.mu.Unlock()
		c.signal()
		c.signalStatus()

		if closeErr := c.ln.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = closeErr
		}
		<-c.serveDone

		c.mu.Lock()
		conns := make([]net.Conn, 0, len(c.conns))
		for conn := range c.conns {
			conns = append(conns, conn)
		}
		c.mu.Unlock()
		for _, conn := range conns {
			conn.Close()
		}
		c.handlers.Wait()
		os.RemoveAll(c.dir)
	})
	return err
}

func (c *HookCollector) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *HookCollector) signalStatus() {
	select {
	case c.statusWake <- struct{}{}:
	default:
	}
}

func (c *HookCollector) serve() {
	defer close(c.serveDone)
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			conn.Close()
			return
		}
		c.conns[conn] = struct{}{}
		c.handlers.Add(1)
		c.mu.Unlock()
		go c.handle(conn)
	}
}

func (c *HookCollector) handle(conn net.Conn) {
	defer c.handlers.Done()
	defer func() {
		c.mu.Lock()
		delete(c.conns, conn)
		c.mu.Unlock()
		conn.Close()
	}()

	_ = conn.SetDeadline(time.Now().Add(hookReadTimeout))
	// One newline-terminated request per connection. Reading to EOF would
	// wait for the forwarder to close, while it waits for this answer.
	data, err := bufio.NewReader(io.LimitReader(conn, hookReadLimit)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		c.note("a hook could not be read: " + err.Error())
		return
	}

	reply := "rejected"
	var message forwardRequest
	if err := json.Unmarshal(bytes.TrimSpace([]byte(data)), &message); err != nil {
		c.note("a malformed hook request was refused: " + err.Error())
	} else if subtle.ConstantTimeCompare([]byte(message.Token), []byte(c.token)) != 1 {
		c.note("a hook with another session's token was refused")
	} else if message.Hook == nil && message.Status == nil {
		c.note("a hook request carried no event")
	} else if message.Hook != nil && message.Status != nil {
		c.note("a hook request carried more than one event")
	} else if message.Status != nil {
		if c.recordStatus(message.Status) {
			reply = "ok"
		}
	} else {
		var hook Hook
		switch err := json.Unmarshal(message.Hook, &hook); {
		case err != nil:
			c.note("a hook event did not decode: " + err.Error())
		case hook.Event == "":
			c.note("a hook event named no event")
		case hook.SessionID != c.options.SessionID:
			c.note("a hook for another session was refused")
		case !knownHooks[hook.Event]:
			c.note("an unsupported hook event " + hook.Event + " was refused")
		default:
			c.record(hook, message.Hook)
			reply = "ok"
		}
	}

	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(conn, reply+"\n")
}

func (c *HookCollector) record(hook Hook, raw json.RawMessage) {
	sum := sha256.Sum256(bytes.TrimSpace(raw))

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if _, duplicate := c.seen[sum]; duplicate {
		return
	}
	c.seen[sum] = struct{}{}
	c.accepted = append(c.accepted, hook)
	c.pending = append(c.pending, hook)
	if c.log != nil {
		record, err := json.Marshal(struct {
			At   time.Time       `json:"at"`
			Hook json.RawMessage `json:"hook"`
		}{time.Now().UTC(), raw})
		if err != nil {
			c.noteLocked("a hook could not be encoded for its log: " + err.Error())
		} else if _, err := c.log.Write(append(record, '\n')); err != nil {
			c.noteLocked("a hook could not be written to its log: " + err.Error())
		}
	}
	c.signal()
}

func (c *HookCollector) note(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.noteLocked(text)
}

func (c *HookCollector) noteLocked(text string) {
	const limit = 64
	if len(c.notes) >= limit {
		return
	}
	c.notes = append(c.notes, text)
}

// forwardRequest is one observation on its way to a collector. Exactly one of
// Hook and Status is set.
type forwardRequest struct {
	Token  string          `json:"token"`
	Hook   json.RawMessage `json:"hook,omitempty"`
	Status json.RawMessage `json:"status,omitempty"`
}

// ForwardHook relays one hook event from stdin to a collector. It is what
// `ploopy hook` runs; it never answers the event or touches a tool call.
func ForwardHook(endpoint, token string, stdin io.Reader) error {
	if endpoint == "" || token == "" {
		return errors.New("claude hooks: no collector configured")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, hookReadLimit))
	if err != nil {
		return err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("claude hooks: no event on stdin")
	}
	return forwardObservation(endpoint, forwardRequest{Token: token, Hook: raw})
}

// ForwardStatus relays one native statusline observation to a collector. It is
// what `ploopy statusline` runs before it renders the author's own line.
func ForwardStatus(endpoint, token string, raw []byte) error {
	if endpoint == "" || token == "" {
		return errors.New("claude hooks: no collector configured")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("claude statusline: no observation on stdin")
	}
	return forwardObservation(endpoint, forwardRequest{Token: token, Status: raw})
}

func forwardObservation(endpoint string, request forwardRequest) error {
	message, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("claude hooks: %w", err)
	}

	conn, err := net.DialTimeout("unix", endpoint, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(hookReadTimeout))
	if _, err := conn.Write(append(message, '\n')); err != nil {
		return err
	}
	reply, err := bufio.NewReader(io.LimitReader(conn, 64)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if answer := strings.TrimSpace(reply); answer != "ok" {
		return fmt.Errorf("claude hooks: the collector refused the event (%s)", answer)
	}
	return nil
}

var claudeVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)`)

// CheckHookSupport fails with an actionable diagnostic when the installed
// Claude Code is older than the version whose lifecycle hooks ploopy knows.
func CheckHookSupport(ctx context.Context) error {
	output, err := exec.CommandContext(ctx, "claude", "--version").Output()
	if err != nil {
		return fmt.Errorf("claude --version: %w", err)
	}
	version := strings.TrimSpace(string(output))
	match := claudeVersionRe.FindStringSubmatch(version)
	if match == nil {
		return fmt.Errorf("claude code version %q is not understood; interactive hooks need %s or newer", firstLine(version), MinClaudeVersion)
	}
	if compareVersion(match[1:], strings.Split(MinClaudeVersion, ".")) < 0 {
		return fmt.Errorf("claude code %s is too old for interactive hooks; ploopy needs %s or newer", match[0], MinClaudeVersion)
	}
	return nil
}

func compareVersion(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		left, _ := strconv.Atoi(a[i])
		right, _ := strconv.Atoi(b[i])
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}
