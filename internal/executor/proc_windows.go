//go:build windows

package executor

import (
	"context"
	"os/exec"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PrepareProcessTree sets basic wait delay; full Job Object lifecycle is
// enforced by RunProcessTree.
func PrepareProcessTree(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.WaitDelay = 2 * time.Second
}

// PrepareProcessTreeWithCancel registers cmd.Cancel for commands constructed
// with exec.CommandContext.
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

// TerminateProcessTree kills a Windows process tree using taskkill /T /F.
func TerminateProcessTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	killCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(killCtx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// SweepProcessTree ensures any stray descendants on Windows are terminated.
func SweepProcessTree(pid int) {
	_ = TerminateProcessTree(pid)
}

// RunProcessTree runs cmd inside a Windows Job Object with KILL_ON_JOB_CLOSE so
// neither CLI nor Python grandchild processes survive cancellation or crash.
func RunProcessTree(ctx context.Context, cmd *exec.Cmd) error {
	var (
		jobMu     sync.Mutex
		job       windows.Handle
		assigned  bool
		jobClosed bool
	)

	if h, err := windows.CreateJobObject(nil, nil); err == nil {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
				LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
			},
		}
		if _, err := windows.SetInformationJobObject(
			h,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err == nil {
			job = h
		} else {
			_ = windows.CloseHandle(h)
		}
	}

	closeJob := func() {
		jobMu.Lock()
		defer jobMu.Unlock()
		if job == 0 || jobClosed {
			return
		}
		if assigned {
			_ = windows.TerminateJobObject(job, 1)
		}
		_ = windows.CloseHandle(job)
		jobClosed = true
	}
	defer closeJob()

	terminate := func() error {
		jobMu.Lock()
		canTerminateJob := job != 0 && assigned && !jobClosed
		j := job
		jobMu.Unlock()
		if canTerminateJob {
			if err := windows.TerminateJobObject(j, 1); err == nil {
				return nil
			}
		}
		if cmd.Process == nil {
			return nil
		}
		if err := TerminateProcessTree(cmd.Process.Pid); err == nil {
			return nil
		}
		return cmd.Process.Kill()
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	if job != 0 && cmd.Process != nil {
		if proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
			assignErr := windows.AssignProcessToJobObject(job, proc)
			_ = windows.CloseHandle(proc)
			if assignErr == nil {
				jobMu.Lock()
				assigned = true
				jobMu.Unlock()
			}
		}
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = terminate()
		case <-done:
		}
	}()
	err := cmd.Wait()
	close(done)
	return err
}
