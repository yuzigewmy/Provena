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
	EnvRuntimeDir  = "PROVENA_RUNTIME_DIR"
	EnvNodeBin     = "PROVENA_NODE_BIN"
	EnvClaudeBin   = "PROVENA_CLAUDE_BIN"
	EnvCodexBin    = "PROVENA_CODEX_BIN"
	EnvCCSwitchBin = "PROVENA_CCSWITCH_BIN"
)

var versionPattern = regexp.MustCompile(`(?i)\b(?:v)?\d+\.\d+(?:\.\d+){0,3}(?:[-+][0-9A-Za-z._-]+)?\b`)

// ComponentStatus describes a resolved runtime binary/package and its integrity.
type ComponentStatus struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Source         string   `json:"source"` // "bundled" | "builtin" | "env" | "path" | "missing"
	Command        string   `json:"command,omitempty"`
	ArgsPrefix     []string `json:"argsPrefix,omitempty"`
	Version        string   `json:"version,omitempty"`
	ExpectedSHA256 string   `json:"expectedSha256,omitempty"`
	ActualSHA256   string   `json:"actualSha256,omitempty"`
	ChecksumOK     bool     `json:"checksumOk"`
	Ready          bool     `json:"ready"`
	Message        string   `json:"message"`
}

// Report is the full runtime/ integrity and availability snapshot.
type Report struct {
	RuntimeDir    string            `json:"runtimeDir,omitempty"`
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
// it checks PROVENA_RUNTIME_DIR, then <executable_dir>/runtime, then ./runtime.
func NewLocator(runtimeDir string) *Locator {
	dir := strings.TrimSpace(runtimeDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv(EnvRuntimeDir))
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
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "runtime"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "runtime"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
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
	if found, err := exec.LookPath("node"); err == nil {
		st.Source = "path"
		st.Command = found
		st.ChecksumOK = true
		st.Ready = true
		st.Message = "开发态回退使用宿主机 PATH 中的 Node.js。"
		return st
	}
	st.Source = "missing"
	st.Message = "未找到内置 runtime/node，且宿主机 PATH 未检测到 node。"
	return st
}

// ResolveClaudeCLI locates bundled runtime/claude-cli (executed via bundled Node) or env/PATH fallback.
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
				st.Message = "内置 claude-cli/cli.js 依赖 Node 运行时，但未找到可用 Node：" + nodeStatus.Message
				return st
			}
			verified := verifyBundledComponent(st, path, nil, entry)
			if verified.Ready {
				verified.Command = nodeStatus.Command
				verified.ArgsPrefix = []string{path}
				verified.Message = "已加载内置 runtime/claude-cli（便携 Node 驱动）。"
			}
			return verified
		}
		return verifyBundledComponent(st, path, nil, entry)
	}
	if found, err := exec.LookPath("claude"); err == nil {
		st.Source = "path"
		st.Command = found
		st.ChecksumOK = true
		st.Ready = true
		st.Message = "开发态回退使用宿主机 PATH 中的 claude。"
		return st
	}
	st.Source = "missing"
	st.Message = "未找到内置 runtime/claude-cli，且宿主机 PATH 未检测到 claude（可执行 scripts/bundle-runtime.sh 打包内置）。"
	return st
}

// ResolveCodexCLI locates bundled runtime/codex-cli native binary or env/PATH fallback.
func (l *Locator) ResolveCodexCLI() ComponentStatus {
	st := ComponentStatus{ID: ComponentCodexCLI, Name: "Codex CLI"}
	if override := strings.TrimSpace(os.Getenv(EnvCodexBin)); override != "" {
		return resolveOverrideBinary(st, override)
	}
	m, _ := l.loadManifestSafe()
	if path, entry, ok := l.bundledPath(m, ComponentCodexCLI,
		filepath.Join("codex-cli", "codex"+exeSuffix()),
		filepath.Join("codex-cli", "bin", "codex"+exeSuffix()),
	); ok {
		return verifyBundledComponent(st, path, nil, entry)
	}
	if found, err := exec.LookPath("codex"); err == nil {
		st.Source = "path"
		st.Command = found
		st.ChecksumOK = true
		st.Ready = true
		st.Message = "开发态回退使用宿主机 PATH 中的 codex。"
		return st
	}
	st.Source = "missing"
	st.Message = "未找到内置 runtime/codex-cli，且宿主机 PATH 未检测到 codex（可执行 scripts/bundle-runtime.sh 打包内置）。"
	return st
}

// ResolveCCSwitch locates bundled runtime/cc-switch CLI if present, or reports
// Provena's native built-in Go CC-Switch SQLite control plane as ready.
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
	if found, err := exec.LookPath("cc-switch"); err == nil {
		st.Source = "path"
		st.Command = found
		st.ChecksumOK = true
		st.Ready = true
		st.Message = "检测到宿主机 cc-switch CLI，且 Provena 内建 SQLite 控制面已就绪。"
		return st
	}
	// Provena embeds a full native Go CC-Switch SQLite engine directly inside the binary.
	st.Source = "builtin"
	st.Version = "builtin-go-sqlite-v1"
	st.ChecksumOK = true
	st.Ready = true
	st.Message = "已内置原生 Go CC-Switch SQLite 控制面（兼容宿主 ~/.cc-switch/cc-switch.db）。"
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
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	text := strings.TrimSpace(out.String())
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
