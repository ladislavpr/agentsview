//go:build !windows

package pty

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"

	creack "github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// Supported reports whether this platform runs built-in terminals.
const Supported = true

// unixProcess is a command running on the slave side of a pty.
type unixProcess struct {
	master *os.File
	tty    string
	cmd    *exec.Cmd
}

// startProcess runs argv[0] with argv[1:] in a new session whose
// controlling terminal is a new pty of the given size.
func startProcess(ctx context.Context, argv []string, dir string, env []string, cols, rows int) (process, error) {
	master, slave, err := creack.Open()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	if err := creack.Setsize(master, &creack.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		_ = master.Close()
		return nil, err
	}
	// creack/pty hands the master out in blocking mode, where Close waits
	// for a Read in flight. A non-blocking duplicate goes through Go's
	// poller, so closing it ends the reader at once.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	_ = master.Close()
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	polled := os.NewFile(uintptr(fd), "/dev/ptmx")

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	// A new session with the pty as its controlling terminal (fd 0 in the
	// child), as a terminal app starts its shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		_ = polled.Close()
		return nil, err
	}
	return &unixProcess{master: polled, tty: slave.Name(), cmd: cmd}, nil
}

func (p *unixProcess) Read(b []byte) (int, error) { return p.master.Read(b) }

func (p *unixProcess) Write(b []byte, deadline time.Time) (int, error) {
	if err := p.master.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	return p.master.Write(b)
}

func (p *unixProcess) TTY() string { return p.tty }

func (p *unixProcess) PID() int { return p.cmd.Process.Pid }

func (p *unixProcess) Resize(cols, rows int) error {
	return creack.Setsize(p.master, &creack.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// Hangup ends the terminal as closing a terminal window does: the shell's
// process group gets SIGHUP, and closing the master hangs up the pty for
// every process still on it.
func (p *unixProcess) Hangup() {
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP)
	_ = p.master.Close()
}

// Kill ends the shell's process group for good.
func (p *unixProcess) Kill() {
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

func (p *unixProcess) CloseMaster() { _ = p.master.Close() }

// Wait waits for the shell to exit and returns its exit code, or -1 when a
// signal ended it.
func (p *unixProcess) Wait() int {
	// A non-zero exit is an error too; the state says which.
	_ = p.cmd.Wait()
	if p.cmd.ProcessState == nil {
		return -1
	}
	return p.cmd.ProcessState.ExitCode()
}
