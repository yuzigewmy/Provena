//go:build windows

package executor

import (
	"context"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type ProcessGroup struct {
	mu        sync.Mutex
	jobHandle syscall.Handle
	pid       int
	closed    bool
}

// StartManagedCommand starts cmd attached to a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, ensuring the entire CLI + Python/Node descendant
// process tree is terminated within milliseconds on cancellation, timeout, or host exit.
func StartManagedCommand(cmd *exec.Cmd) (*ProcessGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pg := &ProcessGroup{pid: cmd.Process.Pid}

	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job != 0 {
		var info jobObjectExtendedLimitInfo
		info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
		ok, _, _ := procSetInformationJobObject.Call(
			job,
			uintptr(jobObjectExtendedLimitInformation),
			uintptr(unsafe.Pointer(&info)),
			unsafe.Sizeof(info),
		)
		assigned := false
		if ok != 0 {
			procHandle, openErr := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(pg.pid))
			if openErr == nil {
				r1, _, _ := procAssignProcessToJobObject.Call(job, uintptr(procHandle))
				_ = syscall.CloseHandle(procHandle)
				assigned = r1 != 0
			}
		}
		if assigned {
			pg.jobHandle = syscall.Handle(job)
		} else {
			_ = syscall.CloseHandle(syscall.Handle(job))
		}
	}
	return pg, nil
}

// Terminate kills the entire process tree immediately and releases OS handles.
func (pg *ProcessGroup) Terminate() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	defer pg.mu.Unlock()
	if pg.closed {
		return
	}
	pg.closed = true

	terminatedViaJob := false
	if pg.jobHandle != 0 {
		r1, _, _ := procTerminateJobObject.Call(uintptr(pg.jobHandle), 1)
		terminatedViaJob = r1 != 0
		_ = syscall.CloseHandle(pg.jobHandle)
		pg.jobHandle = 0
	}
	if !terminatedViaJob && pg.pid > 0 {
		killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = exec.CommandContext(killCtx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pg.pid)).Run()
	}
}

// Release frees the Job Object handle after normal process exit.
func (pg *ProcessGroup) Release() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	defer pg.mu.Unlock()
	if pg.closed {
		return
	}
	pg.closed = true
	if pg.jobHandle != 0 {
		_ = syscall.CloseHandle(pg.jobHandle)
		pg.jobHandle = 0
	}
}
