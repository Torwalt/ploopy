package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/creack/pty"
)

const (
	defaultPTYTerm  = "xterm-256color"
	defaultPTYRows  = 24
	defaultPTYCols  = 80
	defaultPTYGrace = 5 * time.Second
)

// PTYOptions configures an interactive child. A terminal is a byte stream,
// not a line stream: nothing here trims, decodes or interprets it.
type PTYOptions struct {
	Dir     string
	Env     []string // child-only overrides, appended to the inherited environment
	Term    string   // TERM, defaulting to xterm-256color
	Rows    uint16   // terminal height, defaulting to 24
	Cols    uint16   // terminal width, defaulting to 80
	LogPath string   // raw bytes read from the terminal, written verbatim
	Timeout time.Duration
	Grace   time.Duration // how long Kill allows a graceful exit before SIGKILL
}

// PTY is a child process owning a pseudo-terminal as stdin, stdout and stderr.
// It runs as a session leader in its own process group, so a kill takes the
// whole tree. Unlike Proc its output is not divided into lines.
type PTY struct {
	cmd    *exec.Cmd
	master *os.File
	log    *os.File

	logMu   sync.Mutex
	writeMu sync.Mutex

	mu       sync.Mutex
	timedOut bool
	grace    time.Duration

	timer     *time.Timer
	killOnce  sync.Once
	closeOnce sync.Once
	waitOnce  sync.Once
	waitExit  int
	waitTimed bool
	done      chan struct{}
}

// StartPTY runs argv in a new pseudo-terminal. The command is exec'd directly:
// argv is never joined into a shell command, and input arrives as raw bytes.
func StartPTY(ctx context.Context, argv []string, opts PTYOptions) (*PTY, error) {
	if len(argv) == 0 {
		return nil, errors.New("harness: empty argv")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = opts.Dir

	term := opts.Term
	if term == "" {
		term = defaultPTYTerm
	}
	cmd.Env = append(os.Environ(), opts.Env...)
	cmd.Env = append(cmd.Env, "TERM="+term)

	var log *os.File
	if opts.LogPath != "" {
		if err := os.MkdirAll(filepath.Dir(opts.LogPath), 0o755); err != nil {
			return nil, err
		}
		var err error
		if log, err = os.Create(opts.LogPath); err != nil {
			return nil, err
		}
	}

	rows, cols := opts.Rows, opts.Cols
	if rows == 0 {
		rows = defaultPTYRows
	}
	if cols == 0 {
		cols = defaultPTYCols
	}

	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		if log != nil {
			log.Close()
		}
		return nil, err
	}
	// pty.StartWithSize takes the master's descriptor through ioctl, which
	// leaves it blocking. Take it back on a fresh descriptor registered with
	// the runtime poller so Close can interrupt an in-flight Read or Write.
	polled, err := pollableMaster(master)
	if err != nil {
		_ = master.Close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		if log != nil {
			log.Close()
		}
		return nil, err
	}
	master = polled

	grace := opts.Grace
	if grace <= 0 {
		grace = defaultPTYGrace
	}
	p := &PTY{
		cmd:    cmd,
		master: master,
		log:    log,
		grace:  grace,
		done:   make(chan struct{}),
	}
	if opts.Timeout > 0 {
		p.timer = time.AfterFunc(opts.Timeout, func() {
			p.mu.Lock()
			p.timedOut = true
			p.mu.Unlock()
			p.Kill()
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			p.Kill()
		case <-p.done:
		}
	}()
	return p, nil
}

// Read drains raw bytes from the terminal. A master that reports EIO because
// the last slave closed is the end of the output, not an error.
func (p *PTY) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if n > 0 && p.log != nil {
		p.logMu.Lock()
		_, _ = p.log.Write(b[:n])
		p.logMu.Unlock()
	}
	if errors.Is(err, syscall.EIO) {
		err = io.EOF
	}
	return n, err
}

// Write sends raw bytes to the child's terminal.
func (p *PTY) Write(b []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.master.Write(b)
}

// Resize changes the terminal's window size.
func (p *PTY) Resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return fmt.Errorf("harness: invalid terminal size %dx%d", cols, rows)
	}
	return setWinsize(p.master, &pty.Winsize{Rows: rows, Cols: cols})
}

// setWinsize takes the descriptor through SyscallConn rather than Fd: Fd would
// put the pollable master back into blocking mode, and a blocked Write would
// outlive Close again.
func setWinsize(master *os.File, ws *pty.Winsize) error {
	conn, err := master.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCSWINSZ), uintptr(unsafe.Pointer(ws)))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// pollableMaster replaces a blocking master with a duplicate of the same
// terminal registered on the runtime poller. Closing the returned file makes a
// pending Read or Write return instead of leaving it in the kernel.
func pollableMaster(master *os.File) (*os.File, error) {
	fd, err := syscall.Dup(int(master.Fd()))
	if err != nil {
		return nil, err
	}
	// NewFile only registers an existing descriptor with the runtime poller
	// when it is already non-blocking.
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	polled := os.NewFile(uintptr(fd), master.Name())
	if polled == nil {
		_ = syscall.Close(fd)
		return nil, errors.New("harness: could not take over the terminal master")
	}
	if err := master.Close(); err != nil {
		_ = polled.Close()
		return nil, err
	}
	return polled, nil
}

// PID is the child's process id, which is also its process group id.
func (p *PTY) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Wait reaps the child once and reports its exit status, and whether the
// timeout killed it. Descendants that outlived the child are left for Kill.
func (p *PTY) Wait() (int, bool) {
	p.waitOnce.Do(func() {
		err := p.cmd.Wait()
		if p.timer != nil {
			p.timer.Stop()
		}
		close(p.done)

		p.mu.Lock()
		p.waitTimed = p.timedOut
		p.mu.Unlock()

		p.waitExit = 0
		if err != nil {
			p.waitExit = -1
			var coded *exec.ExitError
			if errors.As(err, &coded) {
				p.waitExit = coded.ExitCode()
			}
		}
		if p.waitTimed {
			p.waitExit = 124
		}
	})
	return p.waitExit, p.waitTimed
}

// Kill ends the process group, politely and then not. Descendants that
// outlived their parent are still in the group, so they are reached too.
func (p *PTY) Kill() {
	p.killOnce.Do(func() {
		if p.cmd.Process == nil {
			return
		}
		pgid := -p.cmd.Process.Pid
		_ = syscall.Kill(pgid, syscall.SIGTERM)
		go p.terminate(pgid)
	})
}

// terminate escalates once the group has had its grace. Closing the master
// afterwards releases a reader still blocked on a descendant's tty.
func (p *PTY) terminate(pgid int) {
	deadline := time.Now().Add(p.grace)
	for {
		if syscall.Kill(pgid, 0) != nil {
			p.Close()
			return
		}
		if !time.Now().Before(deadline) {
			_ = syscall.Kill(pgid, syscall.SIGKILL)
			p.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Close closes the terminal and its log. It is safe to call more than once,
// and it releases a Read or Write waiting on the terminal.
func (p *PTY) Close() error {
	var err error
	p.closeOnce.Do(func() {
		if p.master != nil {
			err = p.master.Close()
		}
		p.logMu.Lock()
		if p.log != nil {
			if logErr := p.log.Close(); err == nil {
				err = logErr
			}
		}
		p.logMu.Unlock()
	})
	return err
}
