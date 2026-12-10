package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const maxInlineClaudeSystemContractBytes = 2048

// ClaudeCLIAdapter drives the bundled Claude Code CLI (`runtime/node` + `runtime/claude-cli/cli.js`)
// in headless streaming JSONL mode (`claude -p --output-format stream-json --verbose`),
// isolated via CLAUDE_CONFIG_DIR and governed by cross-platform ProcessGroup + IdleWatchdog (§3.2).
type ClaudeCLIAdapter struct{}

func NewClaudeCLIAdapter() *ClaudeCLIAdapter {
	return &ClaudeCLIAdapter{}
}

func (a *ClaudeCLIAdapter) Kind() EngineKind {
	return EngineClaudeCLI
}

func (a *ClaudeCLIAdapter) Execute(ctx context.Context, inv AdapterInvocation, onEvent func(ExecEvent)) (AdapterOutput, error) {
	if inv.Locator == nil {
		return AdapterOutput{}, errors.New("claude-cli adapter requires runtime locator")
	}
	if inv.Sandbox == nil {
		return AdapterOutput{}, errors.New("claude-cli adapter requires materialized sandbox")
	}

	resolvedCmd, err := inv.Locator.ResolveCommand(ctx, ComponentClaudeCLI)
	if err != nil {
		return AdapterOutput{}, err
	}

	maxTurns := inv.Spec.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 12
	}

	args := make([]string, 0, len(resolvedCmd.PrefixArgs)+24)
	args = append(args, resolvedCmd.PrefixArgs...)
	args = append(args,
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--setting-sources", "user,project",
		"--max-turns", strconv.Itoa(maxTurns),
	)

	if model := strings.TrimSpace(inv.ResolvedModel); model != "" {
		args = append(args, "--model", model)
	}

	builtInTools, allowedTools, permMode := buildClaudeToolAndPermissionFlags(inv.Spec, inv.MCPConfigPath != "")
	args = append(args, "--tools", builtInTools, "--permission-mode", permMode)
	if allowedTools != "" {
		args = append(args, "--allowedTools", allowedTools)
	}

	if mcpPath := strings.TrimSpace(inv.MCPConfigPath); mcpPath != "" {
		args = append(args, "--strict-mcp-config", "--mcp-config", mcpPath)
	}

	if sysPrompt := buildClaudeAppendSystemPrompt(inv.Spec); sysPrompt != "" && inv.Spec.ResumeSessionID == "" {
		args = append(args, "--append-system-prompt", sysPrompt)
	}

	if resumeID := strings.TrimSpace(inv.Spec.ResumeSessionID); resumeID != "" {
		args = append(args, "--resume", resumeID)
	}

	stdinPrompt := buildClaudeStdinPrompt(inv.Spec)
	cmd := exec.Command(resolvedCmd.Executable, args...)
	cmd.Dir = inv.Sandbox.WorkDir
	cmd.Env = inv.SubprocessEnv
	cmd.Stdin = strings.NewReader(stdinPrompt)

	norm := NewStreamNormalizer(EngineClaudeCLI, inv.ResolvedModel, maxTurns, onEvent)
	stoppedEarly, runErr := RunManagedSubprocess(ctx, cmd, inv.Sandbox.WorkDir, inv.Spec.IdleTimeout, func(stream, line string) bool {
		return norm.FeedLine(stream, line)
	})

	summary := norm.Summary()
	if summary.ResolvedModel == "" {
		summary.ResolvedModel = inv.ResolvedModel
	}

	if isResErr, _, errMsg := norm.ResultError(); isResErr {
		return summary, fmt.Errorf("claude-cli 执行失败: %s", errMsg)
	}
	if runErr != nil && !stoppedEarly {
		// Note: Claude Code exits non-zero on error_max_turns even if deliverable was written;
		// allow harvesting when subtype == "error_max_turns" so warm --resume repair can finish it.
		_, subtype, diag := norm.ResultError()
		if subtype != "error_max_turns" {
			if diag != "" {
				return summary, fmt.Errorf("claude-cli 进程异常退出 (%v): %s", runErr, diag)
			}
			return summary, fmt.Errorf("claude-cli 进程异常退出: %w", runErr)
		}
	}

	// In read-only or no-tools mode, Write/Edit tools are intentionally disabled; materialize
	// the assistant's final text into the primary required output inside out/ (overwriting prior read-only attempts on --resume).
	if inv.Spec.Sandbox != SandboxWorkspaceWrite {
		materializePrimaryDeliverable(inv.Sandbox, inv.Spec.ExpectedOutputs, summary.FinalText, true)
	}

	return summary, nil
}

func buildClaudeToolAndPermissionFlags(spec TaskSpec, hasPeerMCP bool) (builtInTools, allowedTools, permissionMode string) {
	switch spec.Sandbox {
	case SandboxNoTools:
		return "", "", "dontAsk"

	case SandboxReadOnly:
		tools := []string{"Read", "Glob", "Grep"}
		if spec.AllowWebSearch {
			tools = append(tools, "WebSearch", "WebFetch")
		}
		allowed := append([]string{}, tools...)
		if hasPeerMCP {
			allowed = append(allowed, "mcp__peer_critic__consult_peer_reviewer")
		}
		return strings.Join(tools, ","), strings.Join(allowed, ","), "dontAsk"

	default: // SandboxWorkspaceWrite
		tools := []string{"Read", "Write", "Edit", "Glob", "Grep", "Bash"}
		if spec.AllowWebSearch {
			tools = append(tools, "WebSearch", "WebFetch")
		}
		allowed := append([]string{}, tools...)
		if hasPeerMCP {
			allowed = append(allowed, "mcp__peer_critic__consult_peer_reviewer")
		}
		return strings.Join(tools, ","), strings.Join(allowed, ","), "acceptEdits"
	}
}

// buildClaudeAppendSystemPrompt keeps Windows CreateProcessW command-line length well below 32 KiB
// by inlining short contracts (<= 2 KB) and referencing `.provena/STEP_CONTRACT.md` for long ones.
func buildClaudeAppendSystemPrompt(spec TaskSpec) string {
	contract := strings.TrimSpace(spec.SystemContract)
	if contract == "" {
		return ""
	}
	if len(contract) <= maxInlineClaudeSystemContractBytes {
		return contract
	}
	if strings.EqualFold(spec.Language, "en") {
		return "Read and strictly follow the full stage contract materialized at `.provena/STEP_CONTRACT.md` before producing deliverables in `out/`."
	}
	return "执行前请先读取并严格遵循 `.provena/STEP_CONTRACT.md` 中的完整阶段交付契约，将正式产物写入 `out/`。"
}

func buildClaudeStdinPrompt(spec TaskSpec) string {
	userPrompt := strings.TrimSpace(spec.UserPrompt)
	if userPrompt == "" {
		if strings.EqualFold(spec.Language, "en") {
			return "Execute the stage task according to `.provena/STEP_CONTRACT.md`."
		}
		return "请按照 `.provena/STEP_CONTRACT.md` 执行本阶段任务。"
	}
	return userPrompt + "\n"
}

func materializePrimaryDeliverable(sbx *Sandbox, contracts []OutputContract, finalText string, overwriteExisting bool) {
	if sbx == nil || strings.TrimSpace(finalText) == "" {
		return
	}
	for _, c := range contracts {
		if !c.Required {
			continue
		}
		rel, err := cleanRelativePath(c.RelPath)
		if err != nil {
			continue
		}
		normSlash := filepath.ToSlash(rel)
		if !strings.HasPrefix(normSlash, "out/") {
			continue
		}
		dst := filepath.Join(sbx.WorkDir, rel)
		_, statErr := os.Stat(dst)
		if overwriteExisting || errors.Is(statErr, os.ErrNotExist) {
			_ = os.MkdirAll(filepath.Dir(dst), 0o700)
			_ = os.WriteFile(dst, []byte(finalText), 0o600)
		}
		break
	}
}
