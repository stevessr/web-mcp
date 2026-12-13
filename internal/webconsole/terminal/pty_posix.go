//go:build linux || darwin

package terminal

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const supported = true

func start(cmd *exec.Cmd) (*os.File, error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, err
	}
	defer master.Close()
	defer slave.Close()
	if err = pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		return nil, err
	}

	// Use a pollable nonblocking master. Close interrupts reads and a process
	// that isn't reading cannot leave our worker blocked in a kernel write.
	// Use SyscallConn: calling File.Fd on a Go-managed pollable fd toggles it
	// back to blocking.
	raw, err := master.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var dupErr error
	if err = raw.Control(func(value uintptr) {
		fd, dupErr = unix.FcntlInt(value, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	console := os.NewFile(uintptr(fd), "web-mcp-terminal")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err = cmd.Start(); err != nil {
		_ = console.Close()
		return nil, err
	}
	return console, nil
}

func resize(console *os.File, cols, rows uint16) error {
	// Do not call File.Fd, which would disable the nonblocking poller.
	raw, err := console.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	}); err != nil {
		return err
	}
	return ioctlErr
}
