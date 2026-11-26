package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/Torwalt/ploopy/internal/harness/claude"
)

// interactiveVersion is what `claude --version` reports so the adapter's
// capability check sees the version its native hooks were built against.
const interactiveVersion = claude.TestedClaudeVersion

func versionRequest(args []string) bool {
	return len(args) == 1 && (args[0] == "--version" || args[0] == "-v")
}

// interactiveClaudeMode recognises the transport the Claude adapter starts
// without the print options. A real CLI only runs that way on a terminal.
func interactiveClaudeMode(name string, args []string) bool {
	if name != "claude" {
		return false
	}
	for _, arg := range args {
		switch {
		case arg == "-p" || arg == "--print":
			return false
		case strings.HasPrefix(arg, "--input-format="), strings.HasPrefix(arg, "--output-format="):
			return false
		}
	}
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// interactiveClaude drives one native-style session: lifecycle hooks, a JSONL
// transcript and a status line observation, without printing stream-json.
func interactiveClaude(sc Scenario) error {
	dir, err := sandboxDir()
	if err != nil {
		return err
	}
	id := sessionID("claude", os.Args[1:])
	transcripts := filepath.Join(dir, "transcripts")
	if err := os.MkdirAll(transcripts, 0o755); err != nil {
		return err
	}
	transcript := filepath.Join(transcripts, id+".jsonl")
	mark(dir, "pid", id, fmt.Sprintf("%d", os.Getpid()))

	if err := forwardHook(map[string]any{
		"hook_event_name": "SessionStart", "session_id": id,
		"source": "startup", "transcript_path": transcript, "cwd": dir,
	}); err != nil {
		return err
	}
	fmt.Print("? for shortcuts\r\n")

	if term.IsTerminal(int(os.Stdin.Fd())) {
		if state, err := term.MakeRaw(int(os.Stdin.Fd())); err == nil {
			defer term.Restore(int(os.Stdin.Fd()), state)
		}
	}
	prompt, err := interactivePrompt()
	if err != nil {
		return err
	}
	if err := forwardHook(map[string]any{
		"hook_event_name": "UserPromptSubmit", "session_id": id, "prompt": prompt,
	}); err != nil {
		return err
	}

	state, entry, path, err := openState("claude")
	if err != nil {
		return err
	}
	now := time.Now()
	entry.refresh(now)

	if sc.Outcome == "logged-out" {
		fmt.Print("Invalid API key · Please run /login\r\n")
		return fmt.Errorf("not logged in")
	}

	if reset, _, spent := entry.spent(now); sc.Outcome == "limit" || sc.Outcome == "limit-unknown" || spent {
		if reset.IsZero() {
			reset = now.Add(sessionWindow)
		}
		text := limitText(sc.Outcome, reset)
		writeAssistant(transcript, id, "u1", "m1", text)
		if err := forwardHook(map[string]any{
			"hook_event_name": "StopFailure", "session_id": id,
			"error": "rate_limit", "last_assistant_message": text,
		}); err != nil {
			return err
		}
		return waitForExit()
	}

	if sc.Seconds > 0 {
		time.Sleep(time.Duration(sc.Seconds * float64(time.Second)))
	}

	role := role(prompt)
	if role != "" && (sc.Outcome == "done" || sc.Outcome == "red" || sc.Outcome == "dirty") {
		if err := act(role, "claude", prompt, sc.Outcome); err != nil {
			return err
		}
	}

	// A held session never completed its turn, so it consumes nothing.
	if sc.Hold == "before-stop" {
		writeAssistant(transcript, id, "u1", "m1", "Working.")
		mark(dir, "hold", id, "holding")
		return holdForever()
	}

	entry.consume(sc, time.Now())
	if err := saveState(path, state); err != nil {
		return err
	}
	after := copyState(entry)
	if sc.Cost > 0 {
		if err := forwardStatus(interactiveStatus(id, sc.Cost, after)); err != nil {
			return err
		}
	}

	text := message(role, sc.Outcome)
	writeAssistant(transcript, id, "u1", "m1", text)
	if err := forwardHook(map[string]any{
		"hook_event_name": "Stop", "session_id": id, "last_assistant_message": text,
	}); err != nil {
		return err
	}
	if sc.Hold == "after-stop" {
		mark(dir, "stopped", id, "turn ended")
		return holdForever()
	}
	return waitForExit()
}

func interactivePrompt() (string, error) {
	args := os.Args[1:]
	for i, arg := range args {
		if arg == "--" && i+1 < len(args) {
			return args[i+1], nil
		}
	}
	return readBracketedPaste(os.Stdin)
}

func limitText(outcome string, reset time.Time) string {
	if outcome == "limit-unknown" {
		return "You have reached your usage limit. Try again later."
	}
	return "You have reached your usage limit. It resets at " +
		reset.In(time.UTC).Format("3:04pm") + " (UTC)."
}

func interactiveStatus(id string, cost float64, h HarnessState) map[string]any {
	return map[string]any{
		"session_id": id,
		"cost":       map[string]any{"total_cost_usd": cost},
		"rate_limits": map[string]any{
			"five_hour": map[string]any{
				"used_percentage": h.Session.Used * 100,
				"resets_at":       unix(h.Session.ResetAt),
			},
			"seven_day": map[string]any{
				"used_percentage": h.Weekly.Used * 100,
				"resets_at":       unix(h.Weekly.ResetAt),
			},
		},
	}
}

func forwardHook(event map[string]any) error {
	endpoint := os.Getenv(claude.HookEndpointEnv)
	token := os.Getenv(claude.HookTokenEnv)
	if endpoint == "" || token == "" {
		return nil
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return claude.ForwardHook(endpoint, token, bytes.NewReader(raw))
}

func forwardStatus(event map[string]any) error {
	endpoint := os.Getenv(claude.HookEndpointEnv)
	token := os.Getenv(claude.HookTokenEnv)
	if endpoint == "" || token == "" {
		return nil
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return claude.ForwardStatus(endpoint, token, raw)
}

func writeAssistant(path, id, uuid, messageID, text string) {
	record := map[string]any{
		"type": "assistant", "uuid": uuid, "sessionId": id,
		"requestId": "req_" + messageID, "apiBlockIndex": 0,
		"message": map[string]any{
			"id": messageID,
			"usage": map[string]any{
				"input_tokens": 10, "output_tokens": 2,
			},
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
	appendTranscript(path, record)
}

func appendTranscript(path string, records ...any) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			continue
		}
		_, _ = file.Write(append(line, '\n'))
	}
	_ = file.Close()
}

func mark(dir, kind, id, text string) {
	_ = os.WriteFile(filepath.Join(dir, kind+"-"+id), []byte(text+"\n"), 0o644)
}

func holdForever() error {
	for {
		time.Sleep(time.Hour)
	}
}

func waitForExit() error {
	one := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(one)
		if n == 1 && one[0] == 0x04 {
			return nil
		}
		if err != nil {
			return nil
		}
	}
}

// readBracketedPaste reads a work order the adapter pastes once the terminal
// is ready, keeping its newlines and bytes exactly as sent.
func readBracketedPaste(r io.Reader) (string, error) {
	start := []byte("\x1b[200~")
	end := []byte("\x1b[201~")
	var seen []byte
	one := make([]byte, 1)
	for !bytes.Contains(seen, start) {
		if _, err := r.Read(one); err != nil {
			return "", err
		}
		seen = append(seen, one[0])
	}
	content := append([]byte(nil), seen[bytes.Index(seen, start)+len(start):]...)
	for !bytes.HasSuffix(content, end) {
		if _, err := r.Read(one); err != nil {
			return "", err
		}
		content = append(content, one[0])
	}
	return string(content[:len(content)-len(end)]), nil
}
