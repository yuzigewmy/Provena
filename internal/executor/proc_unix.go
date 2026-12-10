//go:build !windows

package executor

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

const unixTerminateGrace = 300 * time.Millisecond

// PrepareProcessTree configures cmd to run in its own process group so
// cancellation cleanly terminates both the CLI and any grandchild processes.
func PrepareProcessTree(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
}

// PrepareProcessTreeWithCancel additionally registers cmd.Cancel for commands
// constructed with exec.CommandContext.
func PrepareProcessTreeWithCancel(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	PrepareProcessTree(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return TerminateProcessTree(cmd.Process.Pid)
	}
}

// TerminateProcessTree sends SIGTERM to the entire process group (-pid),
// waits up to 300ms for graceful exit, then escalates to SIGKILL.
func TerminateProcessTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	deadline := time.Now().Add(unixTerminateGrace)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		if killErr := syscall.Kill(pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			return killErr
		}
	}
	return nil
}

// SweepProcessTree guarantees no lingering grandchild processes remain after Wait().
func SweepProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

// RunProcessTree executes cmd inside an isolated process group tied to ctx.
func RunProcessTree(ctx context.Context, cmd *exec.Cmd) error {
	PrepareProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = TerminateProcessTree(pid)
		case <-done:
		}
	}()
	err := cmd.Wait()
	close(done)
	SweepProcessTree(pid)
	return err
}
