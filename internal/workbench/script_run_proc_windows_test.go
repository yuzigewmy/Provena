//go:build windows

package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestScriptRunWindowsJobObjectKillsDetachedChild(t *testing.T) {
	python := strings.TrimSpace(os.Getenv("WORDEXPORT_TEST_PYTHON"))
	if python == "" {
		if found, err := exec.LookPath("python"); err == nil {
			python = found
		}
	}
	if python == "" {
		t.Skip("no python executable available")
	}

	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "child.pid")
	script := `
import os, subprocess, sys
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"])
with open(sys.argv[1], "w", encoding="utf-8") as f:
    f.write(str(child.pid))
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", script, pidFile)
	cmd.Dir = tmpDir
	if err := runScriptCommand(cmd); err != nil {
		t.Fatalf("runScriptCommand failed: %v", err)
	}

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read child.pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid child pid %q", string(rawPID))
	}

	// Give kernel a brief moment to finalize process termination after Job Object close.
	deadline := time.Now().Add(3 * time.Second)
	for {
		h, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if openErr != nil {
			return // Process already gone.
		}
		var code uint32
		getErr := windows.GetExitCodeProcess(h, &code)
		_ = windows.CloseHandle(h)
		if getErr != nil || code != 259 { // STILL_ACTIVE == 259
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("detached grandchild process %d is still alive after Job Object close", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
