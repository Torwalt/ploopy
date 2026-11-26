package harness

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func requirePTY(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("pty tests need linux or darwin")
	}
	for _, tool := range []string{"sh", "stty", "head"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("pty tests need %s on PATH", tool)
		}
	}
}

func startTestPTY(t *testing.T, ctx context.Context, argv []string, opts PTYOptions) *PTY {
	t.Helper()
	p, err := StartPTY(ctx, argv, opts)
	if err != nil {
		t.Fatalf("StartPTY: %v", err)
	}
	t.Cleanup(func() {
		p.Kill()
		p.Wait()
		p.Close()
	})
	return p
}

type ptyCapture struct {
	mu  sync.Mutex
	buf []byte
}

func (c *ptyCapture) add(b []byte) {
	c.mu.Lock()
	c.buf = append(c.buf, b...)
	c.mu.Unlock()
}

func (c *ptyCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buf)
}

func capturePTY(p *PTY) *ptyCapture {
	c := &ptyCapture{}
	go func() {
		chunk := make([]byte, 4096)
		for {
			n, err := p.Read(chunk)
			if n > 0 {
				c.add(chunk[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

func waitForText(t *testing.T, c *ptyCapture, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(c.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("terminal never showed %q; saw %q", want, c.String())
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return strings.TrimSpace(string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %s never appeared", path)
	return ""
}

func running(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil {
			if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) {
				return data[i+2] != 'Z'
			}
		}
	}
	return true
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for running(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d survived the kill", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPTYIsATerminalOnEveryStream(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := startTestPTY(t, ctx, []string{"sh", "-c", `for fd in 0 1 2; do test -t "$fd" || exit 1; done; printf tty-ok`}, PTYOptions{})
	capture := capturePTY(p)
	waitForText(t, capture, "tty-ok")

	if exit, timed := p.Wait(); exit != 0 || timed {
		t.Fatalf("exit %d timed %v", exit, timed)
	}
}

func TestPTYCarriesMultilineUnicodeBytes(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	payload := "héllo\nwörld\n日本語 — ok\n"
	logPath := t.TempDir() + "/raw.log"
	p := startTestPTY(t, ctx, []string{"sh", "-c", `stty raw -echo; printf ready; head -c "$1"`, "_", strconv.Itoa(len(payload))}, PTYOptions{LogPath: logPath})
	capture := capturePTY(p)
	waitForText(t, capture, "ready")

	if _, err := p.Write([]byte(payload)); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitForText(t, capture, payload)

	if exit, timed := p.Wait(); exit != 0 || timed {
		t.Fatalf("exit %d timed %v", exit, timed)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read raw log: %v", err)
	}
	if !strings.Contains(string(logged), payload) {
		t.Fatalf("raw log %q did not contain the payload", logged)
	}
}

func TestPTYPromptIsDataNotShellInput(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()
	marker := dir + "/pwned"
	out := dir + "/received"
	payload := "one\ntwo $(touch " + marker + ") `touch " + marker + "` ; touch " + marker + "\n"

	p := startTestPTY(t, ctx, []string{"sh", "-c", `stty raw -echo; printf ready; head -c "$1" > "$2"`, "_", strconv.Itoa(len(payload)), out}, PTYOptions{})
	capture := capturePTY(p)
	waitForText(t, capture, "ready")

	if _, err := p.Write([]byte(payload)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if exit, timed := p.Wait(); exit != 0 || timed {
		t.Fatalf("exit %d timed %v", exit, timed)
	}

	received, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read received prompt: %v", err)
	}
	if string(received) != payload {
		t.Fatalf("prompt changed in transit: %q", received)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("prompt was interpreted by a shell: marker exists (%v)", err)
	}
}

func TestPTYCancellationKillsTheWholeTree(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pidPath := t.TempDir() + "/descendant"
	p := startTestPTY(t, ctx, []string{"sh", "-c", `trap '' TERM; sleep 60 & echo $! > "$1"; wait`, "_", pidPath}, PTYOptions{Grace: 150 * time.Millisecond})
	capturePTY(p)
	descendant, _ := strconv.Atoi(waitForFile(t, pidPath))
	parent := p.PID()

	type result struct {
		exit  int
		timed bool
	}
	done := make(chan result, 1)
	go func() {
		exit, timed := p.Wait()
		done <- result{exit, timed}
	}()

	cancel()
	select {
	case got := <-done:
		if got.timed {
			t.Fatal("a cancelled session is not a timeout")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not stop the session")
	}

	if running(parent) {
		t.Fatalf("parent %d outlived cancellation", parent)
	}
	waitGone(t, descendant)
}

func TestPTYTimeoutKillsTheChild(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := startTestPTY(t, ctx, []string{"sh", "-c", `trap '' TERM; sleep 60`}, PTYOptions{
		Timeout: 100 * time.Millisecond,
		Grace:   150 * time.Millisecond,
	})
	capturePTY(p)
	pid := p.PID()

	start := time.Now()
	exit, timed := p.Wait()
	if !timed {
		t.Fatal("the timeout was not reported")
	}
	if exit != 124 {
		t.Fatalf("exit %d, want 124", exit)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %s to stop the child", elapsed)
	}
	waitGone(t, pid)
}

func TestPTYDescendantOutlivesParentUntilKill(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pidPath := t.TempDir() + "/descendant"
	p := startTestPTY(t, ctx, []string{"sh", "-c", `trap '' HUP TERM; sleep 60 & echo $! > "$1"; exit 0`, "_", pidPath}, PTYOptions{Grace: 150 * time.Millisecond})
	capturePTY(p)
	descendant, _ := strconv.Atoi(waitForFile(t, pidPath))

	if exit, timed := p.Wait(); exit != 0 || timed {
		t.Fatalf("exit %d timed %v", exit, timed)
	}
	if !running(descendant) {
		t.Fatal("the fixture's descendant died with its parent")
	}

	p.Kill()
	waitGone(t, descendant)
}

func TestPTYCloseUnblocksAReader(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := startTestPTY(t, ctx, []string{"sh", "-c", `trap '' TERM; sleep 60`}, PTYOptions{Grace: 100 * time.Millisecond})
	read := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, err := p.Read(buf)
		read <- err
	}()
	time.Sleep(50 * time.Millisecond)

	p.Kill()
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("a blocked reader returned without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a blocked reader was not released")
	}
	p.Wait()
}

func TestPTYCloseUnblocksAWriter(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := startTestPTY(t, ctx, []string{"sh", "-c", `exec sleep 60`}, PTYOptions{Grace: 100 * time.Millisecond})

	// The child never reads, and nothing drains the terminal, so a write far
	// beyond the terminal's input buffer parks with most bytes undelivered.
	payload := make([]byte, 64<<20)
	written := make(chan error, 1)
	go func() {
		_, err := p.Write(payload)
		written <- err
	}()
	time.Sleep(time.Second)
	select {
	case err := <-written:
		t.Fatalf("the write returned before Close: %v", err)
	default:
	}

	start := time.Now()
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-written:
		if err == nil {
			t.Fatal("a released write returned without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not release a blocked write")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Close took %s to release a blocked write", elapsed)
	}
}

func TestPTYWaitIsIdempotent(t *testing.T) {
	requirePTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := startTestPTY(t, ctx, []string{"sh", "-c", "exit 7"}, PTYOptions{})
	capturePTY(p)
	firstExit, firstTimed := p.Wait()
	secondExit, secondTimed := p.Wait()
	if firstExit != 7 || firstTimed || secondExit != 7 || secondTimed {
		t.Fatalf("wait returned %d/%v then %d/%v", firstExit, firstTimed, secondExit, secondTimed)
	}
}
