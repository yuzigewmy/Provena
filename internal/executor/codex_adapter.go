package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CodexAdapter executes TaskSpecs via bundled (or PATH fallback) codex-cli
// using flags verified against codex-cli 0.174+:
//   codex [-a never] [--search] exec --json --skip-git-repo-check -s <sandbox> -C <workDir> -o <outFile> -
//   codex [-a never] [--search] exec resume <sessionID> --json --skip-git-repo-check -o <outFile> -
type CodexAdapter struct {
	Command    string
	ArgsPrefix []string
}

// BuildArgs builds exact non-interactive flags for codex-cli 0.174+.
func (a *CodexAdapter) BuildArgs(spec TaskSpec, workDir string) []string {
	args := append([]string{}, a.ArgsPrefix...)
	// Top-level flags must precede `exec` in codex-cli 0.174+.
	args = append(args, "-a", "never")
	if spec.AllowWebSearch {
		args = append(args, "--search")
	}

	outFile := filepath.Join(workDir, "out", "deliverable.md")
	if spec.ResumeSessionID != "" {
		args = append(args, "exec", "resume", spec.ResumeSessionID,
			"--json", "--skip-git-repo-check", "-o", outFile, "-")
		return args
	}

	sandbox := "workspace-write"
	if spec.Sandbox == SandboxReadOnly || spec.Sandbox == SandboxNoTools {
		sandbox = "read-only"
	}
	args = append(args, "exec", "--json", "--skip-git-repo-check", "--color", "never",
		"-s", sandbox, "-C", workDir, "-o", outFile, "-")
	return args
}

// Run executes codex-cli inside workDir with sanitized env, turn budget guard,
// process-tree supervision, idle watchdog, and JSONL event normalization.
func (a *CodexAdapter) Run(ctx context.Context, spec TaskSpec, workDir string, env []string, onEvent func(ExecEvent)) (ExecResult, error) {
	if strings.TrimSpace(a.Command) == "" {
		return ExecResult{}, errors.New("codex-cli executable is not resolved")
	}
	wall := spec.WallTimeout
	if wall <= 0 {
		wall = 10 * time.Minute
	}
	runCtx, cancelWall := context.WithTimeout(ctx, wall)
	defer cancelWall()

	watchCtx, wd, stopWatch := StartIdleWatchdog(runCtx, spec.IdleTimeout, workDir)
	defer stopWatch()

	turnCtx, cancelTurns := context.WithCancel(watchCtx)
	defer cancelTurns()

	args := a.BuildArgs(spec, workDir)
	cmd := exec.Command(a.Command, args...)
	cmd.Dir = workDir
	cmd.Env = env

	prompt := spec.UserPrompt
	if spec.ResumeSessionID == "" && strings.TrimSpace(spec.SystemContract) != "" {
		prompt = "请先严格遵循沙箱根目录下 AGENTS.md 与 .provena/STEP_CONTRACT.md 中的阶段契约。\n\n" + prompt
	}
	cmd.Stdin = bytes.NewReader([]byte(prompt))

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ExecResult{}, fmt.Errorf("codex-cli stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	PrepareProcessTree(cmd)
	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		return ExecResult{}, fmt.Errorf("start codex-cli: %w", err)
	}
	pid := cmd.Process.Pid
	doneCh := make(chan struct{})
	go func() {
		select {
		case <-turnCtx.Done():
			_ = TerminateProcessTree(pid)
		case <-doneCh:
		}
	}()

	maxTurns := spec.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 12
	}

	var (
		res           ExecResult
		lastAgentText string
		turnsUsed     int
		hitTurnCap    bool
		seq           int64
	)
	res.RunID = spec.RunID
	res.Engine = EngineCodexCLI
	res.WorkDir = workDir

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), MaxJSONLLineBytes)
	for scanner.Scan() {
		wd.Touch()
		evs, tid, usage, completed, msgText := NormalizeCodexLine(scanner.Bytes())
		if tid != "" {
			res.SessionID = tid
		}
		if msgText != "" {
			lastAgentText = msgText
		}
		if usage != nil {
			res.Usage.InputTokens += usage.InputTokens
			res.Usage.CachedTokens += usage.CachedTokens
			res.Usage.OutputTokens += usage.OutputTokens
		}
		if completed {
			turnsUsed++
			res.Usage.NumTurns = turnsUsed
		}
		for _, ev := range evs {
			seq++
			ev.Seq = seq
			ev.Turn = turnsUsed
			ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
			res.Events = append(res.Events, ev)
			if onEvent != nil {
				onEvent(ev)
			}
		}
		if completed && turnsUsed >= maxTurns {
			hitTurnCap = true
			cancelTurns()
			break
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	close(doneCh)
	SweepProcessTree(pid)

	res.Usage.DurationMs = time.Since(startedAt).Milliseconds()
	if wd.Triggered() {
		return res, ErrIdleTimeout
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if runCtx.Err() != nil {
		return res, runCtx.Err()
	}
	if scanErr != nil && !hitTurnCap {
		return res, fmt.Errorf("read codex-cli stream: %w", scanErr)
	}
	if waitErr != nil && !hitTurnCap {
		msg := strings.TrimSpace(stderrBuf.String())
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return res, fmt.Errorf("codex-cli failed: %w (%s)", waitErr, msg)
	}
	res.Deliverable = lastAgentText
	return res, nil
}
