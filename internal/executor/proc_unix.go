//go:build !windows

package executor

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type ProcessGroup struct {
	mu     sync.Mutex
	pgid   int
	closed bool
}

// StartManagedCommand starts cmd in a dedicated Unix process group (Setpgid: true)
// so cancellation sends SIGTERM -> 300ms grace -> SIGKILL to the entire process tree.
func StartManagedCommand(cmd *exec.Cmd) (*ProcessGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &ProcessGroup{pgid: cmd.Process.Pid}, nil
}

func (pg *ProcessGroup) Terminate() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	if pg.closed || pg.pgid <= 0 {
		pg.closed = true
		pg.mu.Unlock()
		return
	}
	pgid := pg.pgid
	pg.closed = true
	pg.mu.Unlock()

	if err := syscall.Kill(-pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

func (pg *ProcessGroup) Release() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	pg.closed = true
	pg.mu.Unlock()
}
