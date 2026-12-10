package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ClaudeAdapter executes TaskSpecs via bundled (or PATH fallback) claude-cli
// using `claude -p --output-format stream-json --verbose` and `--resume`.
type ClaudeAdapter struct {
	Command    string
	ArgsPrefix []string
}

// BuildArgs constructs the exact non-interactive CLI flags for claude-cli (§3.2).
func (a *ClaudeAdapter) BuildArgs(spec TaskSpec, workDir string) []string {
	args := append([]string{}, a.ArgsPrefix...)
	args = append(args, "-p", "--output-format", "stream-json", "--verbose")

	maxTurns := spec.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 12
	}

	if spec.ResumeSessionID != "" {
		args = append(args, "--resume", spec.ResumeSessionID, "--max-turns", strconv.Itoa(maxTurns))
		return args
	}

	args = append(args, "--setting-sources", "user,project")
	contractPath := filepath.Join(workDir, ".provena", "STEP_CONTRACT.md")
	if info, err := os.Stat(contractPath); err == nil && !info.IsDir() {
		args = append(args, "--append-system-prompt-file", contractPath)
	}
	args = append(args, "--max-turns", strconv.Itoa(maxTurns))

	switch spec.Sandbox {
	case SandboxReadOnly:
		tools := []string{"Read", "Glob", "Grep"}
		if spec.AllowWebSearch {
			tools = append(tools, "WebSearch", "WebFetch")
		}
		args = append(args, "--allowedTools", strings.Join(tools, ","))
	case SandboxNoTools:
		args = append(args, "--tools", "")
	default: // SandboxWorkspaceWrite
		tools := []string{"Read", "Write", "Edit", "Glob", "Grep", "Bash"}
		if spec.AllowWebSearch {
			tools = append(tools, "WebSearch", "WebFetch")
		}
		args = append(args, "--allowedTools", strings.Join(tools, ","), "--permission-mode", "acceptEdits")
	}
	return args
}

// Run executes claude-cli inside workDir with sanitized env, process-tree cleanup,
// idle watchdog, and live JSONL event normalization.
func (a *ClaudeAdapter) Run(ctx context.Context, spec TaskSpec, workDir string, env []string, onEvent func(ExecEvent)) (ExecResult, error) {
	if strings.TrimSpace(a.Command) == "" {
		return ExecResult{}, errors.New("claude-cli executable is not resolved")
	}
	wall := spec.WallTimeout
	if wall <= 0 {
		wall = 10 * time.Minute
	}
	runCtx, cancelWall := context.WithTimeout(ctx, wall)
	defer cancelWall()

	watchCtx, wd, stopWatch := StartIdleWatchdog(runCtx, spec.IdleTimeout, workDir)
	defer stopWatch()

	args := a.BuildArgs(spec, workDir)
	cmd := exec.Command(a.Command, args...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdin = bytes.NewReader([]byte(spec.UserPrompt))

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ExecResult{}, fmt.Errorf("claude-cli stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	PrepareProcessTree(cmd)
	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		return ExecResult{}, fmt.Errorf("start claude-cli: %w", err)
	}
	pid := cmd.Process.Pid
	doneCh := make(chan struct{})
	go func() {
		select {
		case <-watchCtx.Done():
			_ = TerminateProcessTree(pid)
		case <-doneCh:
		}
	}()

	var (
		res       ExecResult
		textBuf   strings.Builder
		finalText string
		cliErr    bool
		seq       int64
	)
	res.RunID = spec.RunID
	res.Engine = EngineClaudeCLI
	res.WorkDir = workDir

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), MaxJSONLLineBytes)
	for scanner.Scan() {
		wd.Touch()
		line := scanner.Bytes()
		evs, sid, model, usage, ftext, isErr := NormalizeClaudeLine(line)
		if sid != "" {
			res.SessionID = sid
		}
		if model != "" {
			res.ResolvedModel = model
		}
		if usage != nil {
			res.Usage = *usage
		}
		if ftext != "" {
			finalText = ftext
		}
		if isErr {
			cliErr = true
		}
		for _, ev := range evs {
			seq++
			ev.Seq = seq
			ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
			if ev.Kind == EventTextDelta {
				textBuf.WriteString(ev.Text)
			}
			res.Events = append(res.Events, ev)
			if onEvent != nil {
				onEvent(ev)
			}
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
	if scanErr != nil {
		return res, fmt.Errorf("read claude-cli stream: %w", scanErr)
	}
	if waitErr != nil || cliErr {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg == "" {
			msg = strings.TrimSpace(finalText)
		}
		if len(msg) > 400 {
			msg = msg[:400]
		}
		if waitErr != nil {
			return res, fmt.Errorf("claude-cli failed: %w (%s)", waitErr, msg)
		}
		return res, fmt.Errorf("claude-cli reported execution error: %s", msg)
	}

	if strings.TrimSpace(finalText) != "" {
		res.Deliverable = finalText
	} else {
		res.Deliverable = textBuf.String()
	}
	return res, nil
}
