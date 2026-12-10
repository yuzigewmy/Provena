package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	ComponentNode      = "node"
	ComponentClaudeCLI = "claude-cli"
	ComponentCodexCLI  = "codex-cli"
	ComponentCCSwitch  = "cc-switch"

	ManifestFilename = "manifest.json"
)

var versionTokenPattern = regexp.MustCompile(`(?i)\b(?:v)?\d+\.\d+(?:\.\d+){0,3}(?:[-+][0-9A-Za-z._-]+)?\b`)

type RuntimeManifest struct {
	SchemaVersion int                          `json:"schemaVersion"`
	GeneratedAt   string                       `json:"generatedAt"`
	Platform      string                       `json:"platform"`
	Arch          string                       `json:"arch"`
	Components    map[string]ManifestComponent `json:"components"`
}

type ManifestComponent struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Entry       string `json:"entry"`                 // Relative to runtime/, e.g. "node/node.exe" or "claude-cli/node_modules/@anthropic-ai/claude-code/cli.js"
	Runner      string `json:"runner,omitempty"`      // Optional component ID used to run Entry (e.g. "node" for claude-cli JS)
	SHA256      string `json:"sha256"`                // Hex SHA-256 of Entry file
	Bytes       int64  `json:"bytes"`                 // Exact byte size of Entry file
	PackageName string `json:"packageName,omitempty"` // Optional npm or release identifier
}

type ResolvedCommand struct {
	Executable string
	PrefixArgs []string
	Source     string // "bundled" | "env-override" | "host-fallback"
	Version    string
}

type Locator struct {
	runtimeDir     string
	allowHostTools bool
}

func NewLocator(runtimeDir string, allowHostFallback bool) *Locator {
	resolved := strings.TrimSpace(runtimeDir)
	if resolved == "" {
		resolved = discoverDefaultRuntimeDir()
	}
	return &Locator{
		runtimeDir:     resolved,
		allowHostTools: allowHostFallback,
	}
}

func (l *Locator) RuntimeDir() string {
	if l == nil {
		return ""
	}
	return l.runtimeDir
}

func discoverDefaultRuntimeDir() string {
	candidates := make([]string, 0, 4)
	if envDir := strings.TrimSpace(os.Getenv("PROVENA_RUNTIME_DIR")); envDir != "" {
		candidates = append(candidates, envDir)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "runtime"),
			filepath.Join(filepath.Dir(exeDir), "runtime"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "runtime"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(c, ManifestFilename)); err == nil && info.Mode().IsRegular() {
			if abs, absErr := filepath.Abs(c); absErr == nil {
				return abs
			}
			return c
		}
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "runtime")
	}
	return "runtime"
}

func (l *Locator) LoadManifest() (RuntimeManifest, error) {
	if l == nil || strings.TrimSpace(l.runtimeDir) == "" {
		return RuntimeManifest{}, os.ErrNotExist
	}
	manifestPath := filepath.Join(l.runtimeDir, ManifestFilename)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return RuntimeManifest{}, err
	}
	var m RuntimeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return RuntimeManifest{}, fmt.Errorf("invalid runtime/manifest.json: %w", err)
	}
	return m, nil
}

// ProbeAll checks bundled runtime integrity against runtime/manifest.json first,
// falling back to host PATH only when runtime/ is absent in local source development.
func (l *Locator) ProbeAll(ctx context.Context) ([]EngineStatus, error) {
	ordered := []string{ComponentNode, ComponentClaudeCLI, ComponentCodexCLI, ComponentCCSwitch}
	manifest, manifestErr := l.LoadManifest()
	hasManifest := manifestErr == nil

	statuses := make([]EngineStatus, 0, len(ordered))
	byID := make(map[string]EngineStatus, len(ordered))

	for _, id := range ordered {
		st := l.probeOne(ctx, id, manifest, hasManifest, manifestErr, byID)
		byID[id] = st
		statuses = append(statuses, st)
	}
	return statuses, nil
}

func (l *Locator) ResolveCommand(ctx context.Context, componentID string) (ResolvedCommand, error) {
	statuses, err := l.ProbeAll(ctx)
	if err != nil {
		return ResolvedCommand{}, err
	}
	byID := make(map[string]EngineStatus, len(statuses))
	for _, st := range statuses {
		byID[st.ComponentID] = st
	}
	target, ok := byID[componentID]
	if !ok {
		return ResolvedCommand{}, fmt.Errorf("unknown runtime component %q", componentID)
	}
	if target.Status == "tampered" {
		return ResolvedCommand{}, fmt.Errorf("内置运行时组件 %s 校验失败: %s", componentID, target.Message)
	}
	if target.Status != "ready" && target.Status != "fallback" {
		return ResolvedCommand{}, fmt.Errorf("运行时组件 %s 不可用: %s", componentID, target.Message)
	}
	var prefix []string
	if target.EntryScript != "" {
		prefix = []string{target.EntryScript}
	}
	return ResolvedCommand{
		Executable: target.Executable,
		PrefixArgs: prefix,
		Source:     target.Source,
		Version:    target.Version,
	}, nil
}

func (l *Locator) probeOne(
	ctx context.Context,
	id string,
	manifest RuntimeManifest,
	hasManifest bool,
	manifestErr error,
	prior map[string]EngineStatus,
) EngineStatus {
	// 1. Explicit developer environment override.
	if envExe := envOverrideForComponent(id); envExe != "" {
		info, err := os.Stat(envExe)
		if err != nil || info.IsDir() {
			return EngineStatus{
				ComponentID: id,
				Status:      "missing",
				Source:      "env-override",
				Message:     fmt.Sprintf("环境变量指定的组件路径不存在: %s", envExe),
			}
		}
		ver := probeBinaryVersion(ctx, envExe, nil)
		return EngineStatus{
			ComponentID: id,
			Status:      "ready",
			Source:      "env-override",
			Version:     ver,
			Executable:  envExe,
			Bytes:       info.Size(),
			Message:     "使用环境变量显式指定的调试运行时。",
		}
	}

	// 2. If manifest.json exists but is corrupt JSON, fail closed immediately.
	if manifestErr != nil && !errors.Is(manifestErr, os.ErrNotExist) {
		return EngineStatus{
			ComponentID: id,
			Status:      "tampered",
			Source:      "bundled",
			Message:     "内置 runtime/manifest.json 格式损坏，已拒绝加载运行时。",
		}
	}

	// 3. Bundled-First verification against runtime/manifest.json.
	if hasManifest {
		comp, ok := manifest.Components[id]
		if ok && strings.TrimSpace(comp.Entry) != "" {
			cleanRel := filepath.Clean(filepath.FromSlash(comp.Entry))
			if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
				return EngineStatus{
					ComponentID: id,
					Status:      "tampered",
					Source:      "bundled",
					Message:     fmt.Sprintf("内置组件 %s 入口路径越界。", id),
				}
			}
			fullEntry := filepath.Join(l.runtimeDir, cleanRel)
			digest, size, hashErr := hashRegularFile(fullEntry)
			if hashErr != nil {
				return EngineStatus{
					ComponentID: id,
					Status:      "missing",
					Source:      "bundled",
					Message:     fmt.Sprintf("内置组件文件缺失: %s", comp.Entry),
				}
			}
			if comp.SHA256 != "" && !strings.EqualFold(digest, comp.SHA256) {
				return EngineStatus{
					ComponentID: id,
					Status:      "tampered",
					Source:      "bundled",
					SHA256:      digest,
					Bytes:       size,
					Message:     fmt.Sprintf("内置组件 %s 的 SHA-256 与清单不一致，疑似损坏或被篡改。", id),
				}
			}
			if comp.Bytes > 0 && size != comp.Bytes {
				return EngineStatus{
					ComponentID: id,
					Status:      "tampered",
					Source:      "bundled",
					SHA256:      digest,
					Bytes:       size,
					Message:     fmt.Sprintf("内置组件 %s 文件大小与清单不一致。", id),
				}
			}

			exe := fullEntry
			var script string
			if comp.Runner == ComponentNode {
				nodeSt, hasNode := prior[ComponentNode]
				if !hasNode || (nodeSt.Status != "ready" && nodeSt.Status != "fallback") {
					return EngineStatus{
						ComponentID: id,
						Status:      "missing",
						Source:      "bundled",
						Version:     comp.Version,
						EntryScript: fullEntry,
						Bytes:       size,
						SHA256:      digest,
						Message:     "内置脚本包完整，但依赖的便携 Node 运行时未就绪。",
					}
				}
				exe = nodeSt.Executable
				script = fullEntry
			}

			ver := strings.TrimSpace(comp.Version)
			if ver == "" {
				var args []string
				if script != "" {
					args = []string{script}
				}
				ver = probeBinaryVersion(ctx, exe, args)
			}
			return EngineStatus{
				ComponentID: id,
				Status:      "ready",
				Source:      "bundled",
				Version:     ver,
				Executable:  exe,
				EntryScript: script,
				Bytes:       size,
				SHA256:      digest,
				Message:     "内置运行时组件完整性校验通过。",
			}
		}
	}

	// 4. Development host PATH fallback when bundled runtime is not packaged yet.
	if l.allowHostTools {
		for _, binName := range hostBinaryNames(id) {
			if found, err := exec.LookPath(binName); err == nil {
				info, statErr := os.Stat(found)
				var size int64
				if statErr == nil {
					size = info.Size()
				}
				ver := probeBinaryVersion(ctx, found, nil)
				return EngineStatus{
					ComponentID: id,
					Status:      "fallback",
					Source:      "host-fallback",
					Version:     ver,
					Executable:  found,
					Bytes:       size,
					Message:     "未打包内置 runtime/，当前回退使用宿主机 PATH 工具。",
				}
			}
		}
	}

	return EngineStatus{
		ComponentID: id,
		Status:      "missing",
		Source:      "none",
		Message:     fmt.Sprintf("未找到内置 runtime/%s，宿主机 PATH 中也未检出对应可执行文件。", id),
	}
}

func envOverrideForComponent(id string) string {
	switch id {
	case ComponentNode:
		return strings.TrimSpace(os.Getenv("PROVENA_NODE_BIN"))
	case ComponentClaudeCLI:
		return strings.TrimSpace(os.Getenv("PROVENA_CLAUDE_BIN"))
	case ComponentCodexCLI:
		return strings.TrimSpace(os.Getenv("PROVENA_CODEX_BIN"))
	case ComponentCCSwitch:
		return strings.TrimSpace(os.Getenv("PROVENA_CCSWITCH_BIN"))
	default:
		return ""
	}
}

func hostBinaryNames(id string) []string {
	switch id {
	case ComponentNode:
		return []string{"node"}
	case ComponentClaudeCLI:
		if runtime.GOOS == "windows" {
			return []string{"claude.cmd", "claude.exe", "claude"}
		}
		return []string{"claude"}
	case ComponentCodexCLI:
		if runtime.GOOS == "windows" {
			return []string{"codex.exe", "codex.cmd", "codex"}
		}
		return []string{"codex"}
	case ComponentCCSwitch:
		if runtime.GOOS == "windows" {
			return []string{"cc-switch.exe", "cc-switch"}
		}
		return []string{"cc-switch"}
	default:
		return nil
	}
}

func hashRegularFile(path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("target is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func probeBinaryVersion(ctx context.Context, exe string, prefixArgs []string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	args := append(append([]string{}, prefixArgs...), "--version")
	cmd := exec.CommandContext(probeCtx, exe, args...)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if match := versionTokenPattern.FindString(line); match != "" {
		return match
	}
	if len(line) > 48 {
		return line[:48]
	}
	return line
}
