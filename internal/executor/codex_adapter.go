package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CodexCLIAdapter drives the bundled native Codex CLI (`runtime/codex-cli/.../codex(.exe)`)
// in non-interactive JSONL mode (`codex [--search] -a never exec --json ...`), isolated via
// CODEX_HOME and supervised with a host-side MaxTurns guardrail and ProcessGroup (§3.2).
type CodexCLIAdapter struct{}

func NewCodexCLIAdapter() *CodexCLIAdapter {
	return &CodexCLIAdapter{}
}

func (a *CodexCLIAdapter) Kind() EngineKind {
	return EngineCodexCLI
}

func (a *CodexCLIAdapter) Execute(ctx context.Context, inv AdapterInvocation, onEvent func(ExecEvent)) (AdapterOutput, error) {
	if inv.Locator == nil {
		return AdapterOutput{}, errors.New("codex-cli adapter requires runtime locator")
	}
	if inv.Sandbox == nil {
		return AdapterOutput{}, errors.New("codex-cli adapter requires materialized sandbox")
	}

	resolvedCmd, err := inv.Locator.ResolveCommand(ctx, ComponentCodexCLI)
	if err != nil {
		return AdapterOutput{}, err
	}

	maxTurns := inv.Spec.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 6
	}

	lastMsgPath := filepath.Join(inv.Sandbox.RunDir, "codex_last_message.md")
	_ = os.Remove(lastMsgPath)

	sandboxFlag := "read-only"
	if inv.Spec.Sandbox == SandboxWorkspaceWrite {
		sandboxFlag = "workspace-write"
	}

	args := make([]string, 0, len(resolvedCmd.PrefixArgs)+20)
	args = append(args, resolvedCmd.PrefixArgs...)

	// Top-level codex flags MUST precede the `exec` subcommand in codex-cli v0.46+.
	if inv.Spec.AllowWebSearch && inv.Spec.Sandbox != SandboxNoTools {
		args = append(args, "--search")
	}
	args = append(args,
		"-a", "never",
		"exec",
		"--json",
		"--skip-git-repo-check",
		"--color", "never",
		"--sandbox", sandboxFlag,
		"-o", lastMsgPath,
	)

	if model := strings.TrimSpace(inv.ResolvedModel); model != "" {
		args = append(args, "-m", model)
	}

	if resumeID := strings.TrimSpace(inv.Spec.ResumeSessionID); resumeID != "" {
		args = append(args, "resume", resumeID, "-")
	} else {
		args = append(args, "-")
	}

	stdinPrompt := buildCodexStdinPrompt(inv.Spec)
	cmd := exec.Command(resolvedCmd.Executable, args...)
	cmd.Dir = inv.Sandbox.WorkDir
	cmd.Env = inv.SubprocessEnv
	cmd.Stdin = strings.NewReader(stdinPrompt)

	norm := NewStreamNormalizer(EngineCodexCLI, inv.ResolvedModel, maxTurns, onEvent)
	stoppedEarly, runErr := RunManagedSubprocess(ctx, cmd, inv.Sandbox.WorkDir, inv.Spec.IdleTimeout, func(stream, line string) bool {
		return norm.FeedLine(stream, line)
	})

	summary := norm.Summary()
	if summary.ResolvedModel == "" {
		summary.ResolvedModel = inv.ResolvedModel
	}

	if rawLast, readErr := os.ReadFile(lastMsgPath); readErr == nil {
		if trimmedLast := strings.TrimSpace(string(rawLast)); trimmedLast != "" && summary.FinalText == "" {
			summary.FinalText = string(rawLast)
		}
	}

	if isResErr, _, errMsg := norm.ResultError(); isResErr && !stoppedEarly {
		return summary, fmt.Errorf("codex-cli 执行失败: %s", errMsg)
	}
	if runErr != nil && !stoppedEarly {
		if diag := strings.TrimSpace(norm.DiagnosticStderr()); diag != "" {
			return summary, fmt.Errorf("codex-cli 进程异常退出 (%v): %s", runErr, diag)
		}
		return summary, fmt.Errorf("codex-cli 进程异常退出: %w", runErr)
	}

	// In read-only / no-tools mode, Codex cannot write inside work/ directly, so always write
	// its final agent message (including on warm `exec resume` repair!). In workspace-write mode,
	// only rescue when the primary required file does not exist yet on disk.
	overwriteOut := inv.Spec.Sandbox != SandboxWorkspaceWrite
	materializePrimaryDeliverable(inv.Sandbox, inv.Spec.ExpectedOutputs, summary.FinalText, overwriteOut)

	return summary, nil
}

func buildCodexStdinPrompt(spec TaskSpec) string {
	if strings.TrimSpace(spec.ResumeSessionID) != "" {
		return strings.TrimSpace(spec.UserPrompt) + "\n"
	}

	var b strings.Builder
	if contract := strings.TrimSpace(spec.SystemContract); contract != "" {
		if len(contract) <= maxInlineClaudeSystemContractBytes {
			b.WriteString("## Stage Contract\n")
			b.WriteString(contract)
			b.WriteString("\n\n")
		} else if strings.EqualFold(spec.Language, "en") {
			b.WriteString("IMPORTANT: Read `.provena/STEP_CONTRACT.md` first and strictly satisfy all output and verification rules.\n\n")
		} else {
			b.WriteString("重要提示：执行前请先读取 `.provena/STEP_CONTRACT.md`，严格遵守阶段交付契约。\n\n")
		}
	}
	if spec.Sandbox == SandboxNoTools {
		if strings.EqualFold(spec.Language, "en") {
			b.WriteString("Respond directly with the final revised text only; do not run shell commands.\n\n")
		} else {
			b.WriteString("请直接输出最终改写文本，不要执行任何命令行或工具调用。\n\n")
		}
	}
	userPrompt := strings.TrimSpace(spec.UserPrompt)
	if userPrompt == "" {
		if strings.EqualFold(spec.Language, "en") {
			userPrompt = "Execute the stage task according to `.provena/STEP_CONTRACT.md`."
		} else {
			userPrompt = "请按照 `.provena/STEP_CONTRACT.md` 执行本阶段任务。"
		}
	}
	b.WriteString(userPrompt)
	b.WriteByte('\n')
	return b.String()
}
