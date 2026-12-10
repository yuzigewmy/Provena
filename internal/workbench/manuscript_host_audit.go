package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"research-agent/internal/executor"
)

// The host executes its installed script against copies of the accepted inputs;
// the CLI's work directory and its copy of the script are never used here.
func (b *ExecutorBridge) auditManuscript(ctx context.Context, spec executor.TaskSpec, markdown string, sources []reviewSource, board ManuscriptBlackboard) ([]paperCheckDiagnostic, error) {
	if b.RepoAgentsDir == "" {
		return nil, fmt.Errorf("稿件复验失败：未找到安装目录的 .agents")
	}
	script, err := filepath.Abs(filepath.Join(b.RepoAgentsDir, "skills", "manuscript-audit", "scripts", "check_manuscript.py"))
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(script)
	if err != nil {
		return nil, fmt.Errorf("稿件复验脚本不可用: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("稿件复验脚本不是文件: %s", script)
	}
	python := strings.TrimSpace(os.Getenv("RESEARCH_SCRIPT_PYTHON"))
	if python == "" {
		python, err = exec.LookPath("python3")
		if err != nil {
			python, err = exec.LookPath("python")
			if err != nil {
				return nil, fmt.Errorf("稿件复验需要 Python，可通过 RESEARCH_SCRIPT_PYTHON 配置: %w", err)
			}
		}
	}
	dir, err := os.MkdirTemp("", "provena-manuscript-audit-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	keys := make([]string, 0, len(sources))
	for _, src := range sources {
		keys = append(keys, src.Key)
	}
	boardJSON, err := json.Marshal(board)
	if err != nil {
		return nil, err
	}
	files := map[string]string{
		"deliverable.md":  markdown,
		"sources.txt":     strings.Join(keys, "\n"),
		"blackboard.json": string(boardJSON),
	}
	args := []string{"-I", "-B", "-X", "utf8", script, "deliverable.md", "--stage", "draft", "--refs", "sources.txt", "--blackboard", "blackboard.json", "--json"}
	for _, f := range spec.WorkspaceFiles {
		if f.Path == claimLedgerPath {
			files["claim-ledger.md"] = f.Content
			args = append(args, "--ledger", "claim-ledger.md")
			break
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			return nil, err
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, python, args...)
	cmd.Dir = dir
	out, runErr := cmd.Output()
	if runCtx.Err() != nil {
		return nil, runCtx.Err()
	}
	var exit *exec.ExitError
	if runErr != nil && !(errors.As(runErr, &exit) && exit.ExitCode() == 1) {
		return nil, fmt.Errorf("执行稿件复验脚本: %w", runErr)
	}
	var report struct {
		Diagnostics []paperCheckDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(out, &report); err != nil || report.Diagnostics == nil {
		return nil, fmt.Errorf("稿件复验脚本未返回有效诊断报告")
	}
	if runErr != nil {
		for _, d := range report.Diagnostics {
			if d.Severity == "error" {
				return report.Diagnostics, nil
			}
		}
		return nil, fmt.Errorf("稿件复验脚本异常退出: %w", runErr)
	}
	return report.Diagnostics, nil
}
