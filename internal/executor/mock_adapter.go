package executor

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// MockStepHandler allows unit tests to customize MockAdapter behavior per TaskSpec,
// including launching real child/grandchild subprocesses inside the managed ProcessGroup
// to verify zero-secret environments, idle watchdogs, and sealed script tamper detection.
type MockStepHandler func(ctx context.Context, inv AdapterInvocation, emit func(ExecEvent)) (AdapterOutput, error)

type MockAdapter struct {
	Handler MockStepHandler
}

func NewMockAdapter(handler MockStepHandler) *MockAdapter {
	return &MockAdapter{Handler: handler}
}

func (m *MockAdapter) Kind() EngineKind {
	return EngineMock
}

func (m *MockAdapter) Execute(ctx context.Context, inv AdapterInvocation, onEvent func(ExecEvent)) (AdapterOutput, error) {
	emit := func(ev ExecEvent) {
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now().UTC()
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}

	sessionID := inv.Spec.ResumeSessionID
	if sessionID == "" {
		sessionID = "mock_ses_" + inv.Spec.RunID
	}
	model := inv.ResolvedModel
	if model == "" {
		model = "mock-model"
	}
	emit(ExecEvent{
		Kind:      EventSessionInit,
		SessionID: sessionID,
		Model:     model,
	})

	if m.Handler != nil {
		out, err := m.Handler(ctx, inv, emit)
		if out.SessionID == "" {
			out.SessionID = sessionID
		}
		if out.ResolvedModel == "" {
			out.ResolvedModel = model
		}
		return out, err
	}

	// Default deterministic behavior: write expected deliverables and emit normalized trace events.
	emit(ExecEvent{Kind: EventThinking, Text: "Mock planning deliverable"})
	text := "# Mock Deliverable\n\n" + strings.TrimSpace(inv.Spec.UserPrompt) + "\n"
	for _, contract := range inv.Spec.ExpectedOutputs {
		if contract.Required {
			dst := filepath.Join(inv.Sandbox.WorkDir, filepath.FromSlash(contract.RelPath))
			_ = os.MkdirAll(filepath.Dir(dst), 0o700)
			_ = os.WriteFile(dst, []byte(text), 0o600)
			emit(ExecEvent{Kind: EventToolCall, ToolName: "Write", ToolInput: contract.RelPath})
			zero := 0
			emit(ExecEvent{Kind: EventToolResult, ToolName: "Write", ToolOutput: "ok", ExitCode: &zero})
		}
	}
	emit(ExecEvent{Kind: EventTextDelta, Text: text})
	emit(ExecEvent{
		Kind:         EventUsageDone,
		SessionID:    sessionID,
		Model:        model,
		TurnNumber:   1,
		InputTokens:  128,
		CachedTokens: 64,
		OutputTokens: 96,
	})
	return AdapterOutput{
		SessionID:     sessionID,
		ResolvedModel: model,
		NumTurns:      1,
		InputTokens:   128,
		CachedTokens:  64,
		OutputTokens:  96,
		FinalText:     text,
	}, nil
}

// RunSubprocessWithWatchdog is the shared process supervisor used by CLI adapters and E0 tests:
// it attaches the command to a cross-platform ProcessGroup (Win32 Job Object / Unix PGID),
// monitors stdout/stderr lines and workDir mtime via IdleWatchdog, and guarantees whole-tree termination.
func RunSubprocessWithWatchdog(
	ctx context.Context,
	cmd *exec.Cmd,
	watchDir string,
	idleTimeout time.Duration,
	onLine func(stream, line string),
) error {
	_, err := RunManagedSubprocess(ctx, cmd, watchDir, idleTimeout, func(stream, line string) bool {
		if onLine != nil {
			onLine(stream, line)
		}
		return false
	})
	return err
}

// RunManagedSubprocess runs cmd inside a managed cross-platform ProcessGroup + IdleWatchdog.
// If shouldStop returns true on any output line (for example, host-enforced MaxTurns reached),
// the entire process tree is terminated cleanly and stoppedEarly=true is returned with nil error.
func RunManagedSubprocess(
	ctx context.Context,
	cmd *exec.Cmd,
	watchDir string,
	idleTimeout time.Duration,
	shouldStop func(stream, line string) bool,
) (stoppedEarly bool, err error) {
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return false, err
	}

	pg, err := StartManagedCommand(cmd)
	if err != nil {
		return false, err
	}
	defer pg.Release()

	watchdog := StartIdleWatchdog(ctx, idleTimeout, watchDir, func() {
		pg.Terminate()
	})
	defer watchdog.Stop()

	cancelStop := context.AfterFunc(ctx, func() {
		pg.Terminate()
	})
	defer cancelStop()

	var earlyStop atomic.Bool
	scanStream := func(name string, r interface{ Read([]byte) (int, error) }) chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 16<<10), 4<<20) // 4 MiB line buffer per §3.3
			for scanner.Scan() {
				watchdog.Touch()
				if shouldStop != nil && shouldStop(name, scanner.Text()) {
					if earlyStop.CompareAndSwap(false, true) {
						pg.Terminate()
					}
				}
			}
		}()
		return done
	}

	outDone := scanStream("stdout", stdoutPipe)
	errDone := scanStream("stderr", stderrPipe)

	waitErr := cmd.Wait()
	<-outDone
	<-errDone

	if earlyStop.Load() {
		pg.Terminate()
		return true, nil
	}
	if watchdog.TimedOut() {
		pg.Terminate()
		return false, ErrIdleTimeout
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		pg.Terminate()
		return false, ctxErr
	}
	return false, waitErr
}
