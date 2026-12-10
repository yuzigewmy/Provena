package runtimepkg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	EnvRuntimeDir        = "PROVENA_RUNTIME_DIR"
	EnvProvenaHome       = "PROVENA_HOME"
	EnvNodeBin           = "PROVENA_NODE_BIN"
	EnvClaudeBin         = "PROVENA_CLAUDE_BIN"
	EnvCodexBin          = "PROVENA_CODEX_BIN"
	EnvCCSwitchBin       = "PROVENA_CCSWITCH_BIN"
	EnvAllowHostFallback = "PROVENA_ALLOW_HOST_CLI_FALLBACK"
)

var versionPattern = regexp.MustCompile(`(?i)\b(?:v)?\d+\.\d+(?:\.\d+){0,3}(?:[-+][0-9A-Za-z._-]+)?\b`)

// ComponentStatus describes a resolved runtime binary/package and its integrity.
type ComponentStatus struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Source         string   `json:"source"` // "bundled" | "builtin" | "env" | "path" | "missing"
	Command        string   `json:"-"`
	ArgsPrefix     []string `json:"-"`
	Version        string   `json:"version,omitempty"`
	ExpectedSHA256 string   `json:"expectedSha256,omitempty"`
	ActualSHA256   string   `json:"actualSha256,omitempty"`
	ChecksumOK     bool     `json:"checksumOk"`
	Ready          bool     `json:"ready"`
	Message        string   `json:"message"`
}

// Report is the full runtime/ integrity and availability snapshot.
type Report struct {
	RuntimeDir    string            `json:"-"`
	Bundled       bool              `json:"bundled"`
	ManifestValid bool              `json:"manifestValid"`
	ManifestError string            `json:"manifestError,omitempty"`
	Platform      string            `json:"platform"`
	Arch          string            `json:"arch"`
	Components    []ComponentStatus `json:"components"`
}

// Locator resolves bundled-first runtime binaries with source-dev PATH fallback.
type Locator struct {
	runtimeDir string
}

// NewLocator returns a Locator rooted at runtimeDir. When runtimeDir is empty,
// it checks PROVENA_RUNTIME_DIR, PROVENA_HOME/runtime, <executable_dir>/.provena/runtime,
// and ./.provena/runtime. It never shares folders with host ~/.claude, ~/.codex, or ~/.cc-switch.
func NewLocator(runtimeDir string) *Locator {
	dir := strings.TrimSpace(runtimeDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv(EnvRuntimeDir))
	}
	if dir == "" {
		if ph := strings.TrimSpace(os.Getenv(EnvProvenaHome)); ph != "" {
			dir = filepath.Join(ph, "runtime")
		}
	}
	if dir == "" {
		dir = discoverDefaultRuntimeDir()
	}
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	return &Locator{runtimeDir: dir}
}

func discoverDefaultRuntimeDir() string {
	candidates := make([]string, 0, 2)
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".provena", "runtime"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, ".provena", "runtime"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	if len(candidates) > 0 {
		return candidates[len(candidates)-1]
	}
	return ""
}

func allowHostFallback() bool {
	return strings.TrimSpace(os.Getenv(EnvAllowHostFallback)) == "1"
}

// RuntimeDir returns the resolved runtime directory (empty if not bundled).
func (l *Locator) RuntimeDir() string {
	if l == nil {
		return ""
	}
	return l.runtimeDir
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func (l *Locator) loadManifestSafe() (*Manifest, error) {
	if l == nil || l.runtimeDir == "" {
		return nil, os.ErrNotExist
	}
	return LoadManifest(l.runtimeDir)
}

func (l *Locator) bundledPath(m *Manifest, id string, fallbacks ...string) (string, ComponentEntry, bool) {
	if l == nil || l.runtimeDir == "" {
		return "", ComponentEntry{}, false
	}
	if m != nil {
		if entry, ok := m.Components[id]; ok && strings.TrimSpace(entry.RelPath) != "" {
			cleaned := filepath.Clean(entry.RelPath)
			if !filepath.IsAbs(cleaned) && !strings.HasPrefix(cleaned, "..") {
				candidate := filepath.Join(l.runtimeDir, cleaned)
				if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
					return candidate, entry, true
				}
			}
		}
	}
	for _, rel := range fallbacks {
		candidate := filepath.Join(l.runtimeDir, rel)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			var entry ComponentEntry
			if m != nil {
				entry = m.Components[id]
			}
			return candidate, entry, true
		}
	}
	return "", ComponentEntry{}, false
}

// ResolveNode locates the bundled portable Node LTS runtime (or env/PATH fallback).
func (l *Locator) ResolveNode() ComponentStatus {
	st := ComponentStatus{ID: ComponentNode, Name: "Node.js LTS"}
	if override := strings.TrimSpace(os.Getenv(EnvNodeBin)); override != "" {
		return resolveOverrideBinary(st, override)
	}
	m, _ := l.loadManifestSafe()
	nodeFallbacks := []string{
		filepath.Join("node", "bin", "node"+exeSuffix()),
		filepath.Join("node", "node"+exeSuffix()),
	}
	if path, entry, ok := l.bundledPath(m, ComponentNode, nodeFallbacks...); ok {
		return verifyBundledComponent(st, path, nil, entry)
	}
	if allowHostFallback() {
		if found, err := exec.LookPath("node"); err == nil {
			st.Source = "path"
			st.Command = found
			st.ChecksumOK = true
			st.Ready = true
			st.Message = "已显式启用开发回退，使用 PATH 中的 Node.js（仍保持 .provena 隔离目录）。"
			return st
		}
	}
	st.Source = "missing"
	st.Message = "未在 .provena/runtime/node 中检测到内置 Node.js（已与本机隔离；可运行 scripts/bundle-runtime.sh 打包进 .provena/runtime/）。"
	return st
}

// ResolveClaudeCLI locates bundled .provena/runtime/claude-cli (executed via bundled Node) or explicit env override.
func (l *Locator) ResolveClaudeCLI() ComponentStatus {
	st := ComponentStatus{ID: ComponentClaudeCLI, Name: "Claude Code CLI"}
	if override := strings.TrimSpace(os.Getenv(EnvClaudeBin)); override != "" {
		return resolveOverrideBinary(st, override)
	}
	m, _ := l.loadManifestSafe()
	// Check native binary first, then JS entrypoint via Node.
	if path, entry, ok := l.bundledPath(m, ComponentClaudeCLI,
		filepath.Join("claude-cli", "claude"+exeSuffix()),
		filepath.Join("claude-cli", "cli.js"),
		filepath.Join("claude-cli", "node_modules", "@anthropic-ai", "claude-code", "cli.js"),
	); ok {
		if strings.HasSuffix(strings.ToLower(path), ".js") {
			nodeStatus := l.ResolveNode()
			if !nodeStatus.Ready {
				st.Source = "bundled"
				st.Ready = false
				st.Message = "内置 .provena/runtime/claude-cli/cli.js 依赖 Node 运行时，但未找到可用内置 Node：" + nodeStatus.Message
				return st
			}
			verified := verifyBundledComponent(st, path, nil, entry)
			if verified.Ready {
				verified.Command = nodeStatus.Command
				verified.ArgsPrefix = []string{path}
				verified.Message = "已加载内置 .provena/runtime/claude-cli（便携 Node 驱动，与宿主机 ~/.claude 隔离）。"
			}
			return verified
		}
		return verifyBundledComponent(st, path, nil, entry)
	}
	if allowHostFallback() {
		if found, err := exec.LookPath("claude"); err == nil {
			st.Source = "path"
			st.Command = found
			st.ChecksumOK = true
			st.Ready = true
			st.Message = "已显式启用开发回退使用 PATH 中的 claude（运行时 HOME 与配置强制隔离在 .provena/runs/）。"
			return st
		}
	}
	st.Source = "missing"
	st.Message = "未在 .provena/runtime/claude-cli 中检测到内置 Claude CLI（已与本机 ~/.claude 隔离；可运行 scripts/bundle-runtime.sh 打包进 .provena/runtime/）。"
	return st
}

// ResolveCodexCLI locates bundled .provena/runtime/codex-cli native binary (or JS wrapper via bundled Node) or explicit env override.
func (l *Locator) ResolveCodexCLI() ComponentStatus {
	st := ComponentStatus{ID: ComponentCodexCLI, Name: "Codex CLI"}
	if override := strings.TrimSpace(os.Getenv(EnvCodexBin)); override != "" {
		return resolveOverrideBinary(st, override)
	}
	m, _ := l.loadManifestSafe()
	if path, entry, ok := l.bundledPath(m, ComponentCodexCLI,
		filepath.Join("codex-cli", "bin", "codex"+exeSuffix()),
		filepath.Join("codex-cli", "codex"+exeSuffix()),
		filepath.Join("codex-cli", "node_modules", "@openai", "codex", "bin", "codex.js"),
	); ok {
		if strings.HasSuffix(strings.ToLower(path), ".js") {
			nodeStatus := l.ResolveNode()
			if !nodeStatus.Ready {
				st.Source = "bundled"
				st.Ready = false
				st.Message = "内置 .provena/runtime/codex-cli/codex.js 依赖内置 Node 运行时，但未找到可用内置 Node：" + nodeStatus.Message
				return st
			}
			verified := verifyBundledComponent(st, path, nil, entry)
			if verified.Ready {
				verified.Command = nodeStatus.Command
				verified.ArgsPrefix = []string{path}
				verified.Message = "已加载内置 .provena/runtime/codex-cli（便携 Node 驱动，与宿主机 ~/.codex 隔离）。"
			}
			return verified
		}
		return verifyBundledComponent(st, path, nil, entry)
	}
	if allowHostFallback() {
		if found, err := exec.LookPath("codex"); err == nil {
			st.Source = "path"
			st.Command = found
			st.ChecksumOK = true
			st.Ready = true
			st.Message = "已显式启用开发回退使用 PATH 中的 codex（运行时 HOME 与配置强制隔离在 .provena/runs/）。"
			return st
		}
	}
	st.Source = "missing"
	st.Message = "未在 .provena/runtime/codex-cli 中检测到内置 Codex CLI（已与本机 ~/.codex 隔离；可运行 scripts/bundle-runtime.sh 打包进 .provena/runtime/）。"
	return st
}

// ResolveCCSwitch locates bundled .provena/runtime/cc-switch CLI if present, or reports
// Provena's native built-in Go CC-Switch SQLite control plane inside .provena/cc-switch/ as ready.
func (l *Locator) ResolveCCSwitch() ComponentStatus {
	st := ComponentStatus{ID: ComponentCCSwitch, Name: "CC-Switch 控制面"}
	if override := strings.TrimSpace(os.Getenv(EnvCCSwitchBin)); override != "" {
		return resolveOverrideBinary(st, override)
	}
	m, _ := l.loadManifestSafe()
	if path, entry, ok := l.bundledPath(m, ComponentCCSwitch,
		filepath.Join("cc-switch", "cc-switch"+exeSuffix()),
		filepath.Join("cc-switch", "bin", "cc-switch"+exeSuffix()),
	); ok {
		return verifyBundledComponent(st, path, nil, entry)
	}
	// Provena embeds a full native Go CC-Switch SQLite engine strictly inside .provena/cc-switch/
	// and never shares or touches host ~/.cc-switch.
	st.Source = "builtin"
	st.Version = "builtin-go-sqlite-v1"
	st.ChecksumOK = true
	st.Ready = true
	st.Message = "已内置原生 Go CC-Switch SQLite 控制面（独立存放于 .provena/cc-switch/，与本机 ~/.cc-switch 完全隔离）。"
	return st
}

func resolveOverrideBinary(st ComponentStatus, override string) ComponentStatus {
	resolved, err := exec.LookPath(override)
	if err != nil {
		st.Source = "env"
		st.Command = override
		st.Ready = false
		st.Message = fmt.Sprintf("环境变量指定的二进制不可用：%s", override)
		return st
	}
	st.Source = "env"
	st.Command = resolved
	st.ChecksumOK = true
	st.Ready = true
	st.Message = "使用环境变量显式覆盖的可执行文件。"
	return st
}

func verifyBundledComponent(st ComponentStatus, path string, argsPrefix []string, entry ComponentEntry) ComponentStatus {
	st.Source = "bundled"
	st.Command = path
	st.ArgsPrefix = argsPrefix
	st.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(entry.SHA256))
	st.Version = strings.TrimSpace(entry.Version)
	actual, _, ok, err := VerifyFileSHA256(path, st.ExpectedSHA256)
	if err != nil {
		st.Ready = false
		st.ChecksumOK = false
		st.Message = fmt.Sprintf("读取内置组件失败：%v", err)
		return st
	}
	st.ActualSHA256 = actual
	st.ChecksumOK = ok
	if !ok {
		st.Ready = false
		st.Message = fmt.Sprintf("内置组件 SHA-256 校验不匹配（期望 %s，实测 %s），已拒绝执行。",
			shortHex(st.ExpectedSHA256), shortHex(actual))
		return st
	}
	st.Ready = true
	if st.ExpectedSHA256 != "" {
		st.Message = "内置运行时 SHA-256 完整性校验通过。"
	} else {
		st.Message = "已加载内置运行时文件（未提供 manifest 哈希锁）。"
	}
	return st
}

func shortHex(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

// InspectAll resolves and probes version strings for all 4 runtime components.
func (l *Locator) InspectAll(ctx context.Context) Report {
	report := Report{
		RuntimeDir: l.RuntimeDir(),
		Platform:   runtime.GOOS,
		Arch:       runtime.GOARCH,
	}
	if report.RuntimeDir != "" {
		if info, err := os.Stat(report.RuntimeDir); err == nil && info.IsDir() {
			report.Bundled = true
		}
	}
	m, err := l.loadManifestSafe()
	if err == nil && m != nil {
		report.ManifestValid = true
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		report.ManifestError = err.Error()
	}

	components := []ComponentStatus{
		l.ResolveNode(),
		l.ResolveClaudeCLI(),
		l.ResolveCodexCLI(),
		l.ResolveCCSwitch(),
	}

	var wg sync.WaitGroup
	for i := range components {
		if !components[i].Ready || components[i].Command == "" || components[i].Source == "builtin" {
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if ver := probeVersion(ctx, components[idx].Command, components[idx].ArgsPrefix); ver != "" {
				components[idx].Version = ver
			}
		}(i)
	}
	wg.Wait()
	report.Components = components
	return report
}

func probeVersion(ctx context.Context, command string, argsPrefix []string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	args := append(append([]string{}, argsPrefix...), "--version")
	cmd := exec.CommandContext(probeCtx, command, args...)
	// Isolate HOME / CLAUDE_CONFIG_DIR / CODEX_HOME even during --version probes so
	// bundled CLIs never touch host ~/.claude, ~/.codex, or ~/.cc-switch.
	if tmpHome, err := os.MkdirTemp("", "provena-probe-*"); err == nil {
		defer os.RemoveAll(tmpHome)
		claudeCfg := filepath.Join(tmpHome, "claude")
		codexCfg := filepath.Join(tmpHome, "codex")
		_ = os.MkdirAll(claudeCfg, 0o700)
		_ = os.MkdirAll(codexCfg, 0o700)
		cmd.Env = []string{
			"PATH=/usr/bin:/bin",
			"HOME=" + tmpHome,
			"USERPROFILE=" + tmpHome,
			"CLAUDE_CONFIG_DIR=" + claudeCfg,
			"CODEX_HOME=" + codexCfg,
			"XDG_CONFIG_HOME=" + filepath.Join(tmpHome, ".config"),
			"XDG_CACHE_HOME=" + filepath.Join(tmpHome, ".cache"),
			"NO_COLOR=1",
			"CI=1",
		}
		if runtime.GOOS == "windows" {
			cmd.Env = append(cmd.Env,
				"SYSTEMROOT="+os.Getenv("SYSTEMROOT"),
				"WINDIR="+os.Getenv("WINDIR"),
				"TEMP="+tmpHome,
				"TMP="+tmpHome,
			)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return ""
	}
	text := strings.TrimSpace(stdout.String())
	if text == "" {
		text = strings.TrimSpace(stderr.String())
	}
	if text == "" {
		return ""
	}
	firstLine := strings.TrimSpace(strings.Split(text, "\n")[0])
	if match := versionPattern.FindString(firstLine); match != "" {
		return match
	}
	if len(firstLine) > 48 {
		firstLine = firstLine[:48]
	}
	return firstLine
}
