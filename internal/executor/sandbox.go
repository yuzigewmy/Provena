package executor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	MaxCoreAgentsMarkdownBytes = 4096
	defaultMaxDeliverableBytes = 4 << 20 // 4 MiB
)

type SandboxConfig struct {
	RunsRootDir string // e.g. <data-dir>/runs
	AgentsRoot  string // Repository or distribution .agents directory (containing rules/AGENTS.md & skills/*)
}

type Sandbox struct {
	RunID         string
	RunDir        string // <runsRoot>/<runID> (short-path normalized on Windows)
	WorkDir       string // <runDir>/work
	HomeDir       string // <runDir>/.sandbox-home
	TempDir       string // <runDir>/tmp
	OutDir        string // <workDir>/out
	ProvenaDir    string // <workDir>/.provena
	MaterialsDir  string // <workDir>/materials
	WorkspaceDir  string // <workDir>/workspace
	SealedScripts map[string]string // sandbox-relative script path -> original hex SHA-256
}

func MaterializeSandbox(cfg SandboxConfig, spec TaskSpec) (*Sandbox, error) {
	runID := strings.TrimSpace(spec.RunID)
	if runID == "" || strings.ContainsAny(runID, `/\:*?"<>|`) || strings.Contains(runID, "..") {
		return nil, errors.New("invalid executor runId")
	}
	if strings.TrimSpace(cfg.RunsRootDir) == "" {
		return nil, errors.New("sandbox runs root directory is required")
	}
	if err := os.MkdirAll(cfg.RunsRootDir, 0o700); err != nil {
		return nil, fmt.Errorf("create runs root: %w", err)
	}

	rawRunDir := filepath.Join(cfg.RunsRootDir, runID)
	if err := os.RemoveAll(rawRunDir); err != nil {
		restoreWritableTree(rawRunDir)
		_ = os.RemoveAll(rawRunDir)
	}
	if err := os.MkdirAll(rawRunDir, 0o700); err != nil {
		return nil, fmt.Errorf("create run sandbox dir: %w", err)
	}
	runDir := ResolveSafeSandboxPath(rawRunDir)

	sbx := &Sandbox{
		RunID:         runID,
		RunDir:        runDir,
		WorkDir:       filepath.Join(runDir, "work"),
		HomeDir:       filepath.Join(runDir, ".sandbox-home"),
		TempDir:       filepath.Join(runDir, "tmp"),
		SealedScripts: make(map[string]string),
	}
	sbx.OutDir = filepath.Join(sbx.WorkDir, "out")
	sbx.ProvenaDir = filepath.Join(sbx.WorkDir, ".provena")
	sbx.MaterialsDir = filepath.Join(sbx.WorkDir, "materials")
	sbx.WorkspaceDir = filepath.Join(sbx.WorkDir, "workspace")

	for _, dir := range []string{
		sbx.WorkDir,
		sbx.HomeDir,
		sbx.TempDir,
		sbx.OutDir,
		filepath.Join(sbx.OutDir, "artifacts"),
		sbx.ProvenaDir,
		sbx.MaterialsDir,
		sbx.WorkspaceDir,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			_ = sbx.Cleanup()
			return nil, fmt.Errorf("create sandbox subdir: %w", err)
		}
	}

	// 1. Mount compact core AGENTS.md & CLAUDE.md (<= 4 KB, read-only 0444).
	coreMD, err := resolveCoreRulesMarkdown(cfg.AgentsRoot, spec)
	if err != nil {
		_ = sbx.Cleanup()
		return nil, err
	}
	agentsMDPath := filepath.Join(sbx.WorkDir, "AGENTS.md")
	claudeMDPath := filepath.Join(sbx.WorkDir, "CLAUDE.md")
	if err := writeReadOnlyFile(agentsMDPath, []byte(coreMD)); err != nil {
		_ = sbx.Cleanup()
		return nil, err
	}
	if err := linkOrCopyReadOnly(agentsMDPath, claudeMDPath); err != nil {
		_ = sbx.Cleanup()
		return nil, err
	}

	// 2. Mount requested skills into both .agents/skills/ and .claude/skills/ (0444, single-language filtered, sealing scripts/*.py).
	if len(spec.Skills) > 0 && strings.TrimSpace(cfg.AgentsRoot) != "" {
		if err := sbx.mountSkills(cfg.AgentsRoot, spec.Skills, spec.Language); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}

	// 3. Populate .provena/ contracts, blackboard, verified sources, evidence metrics, and revision tickets.
	if strings.TrimSpace(spec.SystemContract) != "" {
		if err := writeReadOnlyFile(filepath.Join(sbx.ProvenaDir, "STEP_CONTRACT.md"), []byte(spec.SystemContract)); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}
	if len(spec.BlackboardJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(sbx.ProvenaDir, "MANUSCRIPT_BLACKBOARD.json"), spec.BlackboardJSON); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}
	if len(spec.VerifiedSourcesJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(sbx.ProvenaDir, "verified-sources.json"), spec.VerifiedSourcesJSON); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}
	if len(spec.EvidenceMetricsJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(sbx.ProvenaDir, "evidence-metrics.json"), spec.EvidenceMetricsJSON); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}
	if len(spec.RevisionTickets) > 0 {
		rawTickets, err := json.MarshalIndent(spec.RevisionTickets, "", "  ")
		if err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
		if err := writeReadOnlyFile(filepath.Join(sbx.ProvenaDir, "REVISION_TICKETS.json"), append(rawTickets, '\n')); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
	}

	// 4. Hard-link read-only materials (0444).
	for _, mat := range spec.ReadOnlyMaterials {
		rel, err := cleanRelativePath(mat.Name)
		if err != nil {
			_ = sbx.Cleanup()
			return nil, fmt.Errorf("invalid material mount path %q: %w", mat.Name, err)
		}
		dst := filepath.Join(sbx.MaterialsDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
		if err := linkOrCopyReadOnly(mat.ObjectPath, dst); err != nil {
			_ = sbx.Cleanup()
			return nil, fmt.Errorf("mount material %q: %w", mat.Name, err)
		}
	}

	// 5. Materialize workspace file snapshots.
	workspaceFilePerm := fs.FileMode(0o600)
	if spec.Sandbox == SandboxReadOnly {
		workspaceFilePerm = 0o444
	}
	for _, wf := range spec.WorkspaceFiles {
		rel, err := cleanRelativePath(wf.Path)
		if err != nil {
			_ = sbx.Cleanup()
			return nil, fmt.Errorf("invalid workspace file path %q: %w", wf.Path, err)
		}
		dst := filepath.Join(sbx.WorkspaceDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
		if err := os.WriteFile(dst, wf.Content, 0o600); err != nil {
			_ = sbx.Cleanup()
			return nil, err
		}
		if workspaceFilePerm == 0o444 {
			_ = os.Chmod(dst, 0o444)
		}
	}

	return sbx, nil
}

func resolveCoreRulesMarkdown(agentsRoot string, spec TaskSpec) (string, error) {
	if trimmed := strings.TrimSpace(spec.CoreRulesMarkdown); trimmed != "" {
		return clampCoreMarkdown(trimmed, spec.Language), nil
	}
	isEnglish := isEnglishLanguage(spec.Language)
	if strings.TrimSpace(agentsRoot) != "" {
		var candidates []string
		if isEnglish {
			candidates = []string{
				filepath.Join(agentsRoot, "rules", "AGENTS.en.md"),
				filepath.Join(agentsRoot, "rules", "AGENTS.md"),
			}
		} else {
			candidates = []string{
				filepath.Join(agentsRoot, "rules", "AGENTS.zh.md"),
				filepath.Join(agentsRoot, "rules", "AGENTS.md"),
			}
		}
		for _, candidate := range candidates {
			if raw, err := os.ReadFile(candidate); err == nil && len(raw) > 0 {
				return clampCoreMarkdown(string(raw), spec.Language), nil
			}
		}
	}
	if isEnglish {
		return "# Provena Core Execution Rules\n- Ground every quantitative claim in verified project artifacts or reproducible scripts.\n- Never fabricate citations, DOIs, or experimental metrics.\n- Deliver required outputs inside `out/`.\n", nil
	}
	return "# Provena 核心执行红线\n- 所有定量结论与实验指标必须源自沙箱内已核验资料或可复现脚本输出。\n- 严禁杜撰参考文献、DOI 或口头编造实验数据。\n- 请按 `.provena/STEP_CONTRACT.md` 将正式交付物写入 `out/` 目录。\n", nil
}

func isEnglishLanguage(lang string) bool {
	norm := strings.ToLower(strings.TrimSpace(lang))
	return norm == "en" || strings.HasPrefix(norm, "en-") || strings.HasPrefix(norm, "en_")
}

// clampCoreMarkdown enforces the <= 4 KB core AGENTS.md budget to prevent context dilution.
func clampCoreMarkdown(content, lang string) string {
	raw := []byte(strings.TrimSpace(content) + "\n")
	if len(raw) <= MaxCoreAgentsMarkdownBytes {
		return string(raw)
	}
	suffix := "\n<!-- truncated to <=4KB core budget -->\n"
	if !strings.EqualFold(lang, "en") {
		suffix = "\n<!-- 已按 <=4KB 常驻预算裁剪 -->\n"
	}
	limit := MaxCoreAgentsMarkdownBytes - len(suffix)
	for limit > 0 && !utf8.RuneStart(raw[limit]) {
		limit--
	}
	return string(raw[:limit]) + suffix
}

// mountSkills mounts requested skills into both .agents/skills/ and .claude/skills/ as read-only (0444),
// enforcing single-language filtering (§5.2, §5.5): for English tasks (`lang == "en"`), `<name>.en.md`
// overrides `<name>.md` and `.zh.md` files are excluded; for Chinese tasks, `<name>.en.md` files are excluded.
func (s *Sandbox) mountSkills(agentsRoot string, skillNames []string, lang string) error {
	isEnglish := isEnglishLanguage(lang)
	seen := make(map[string]bool, len(skillNames))
	for _, skill := range skillNames {
		skill = strings.TrimSpace(skill)
		if skill == "" || seen[skill] {
			continue
		}
		seen[skill] = true
		if strings.ContainsAny(skill, `/\:*?"<>|`) || strings.Contains(skill, "..") {
			return fmt.Errorf("invalid skill identifier %q", skill)
		}
		srcSkillDir := filepath.Join(agentsRoot, "skills", skill)
		info, err := os.Stat(srcSkillDir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("skill directory not found: %s", skill)
		}
		err = filepath.WalkDir(srcSkillDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			relFromSkill, err := filepath.Rel(srcSkillDir, path)
			if err != nil {
				return err
			}
			dstRel, include := selectSingleLanguageSkillFile(srcSkillDir, relFromSkill, isEnglish)
			if !include {
				return nil
			}
			agentsDst := filepath.Join(s.WorkDir, ".agents", "skills", skill, dstRel)
			claudeDst := filepath.Join(s.WorkDir, ".claude", "skills", skill, dstRel)
			for _, dst := range []string{agentsDst, claudeDst} {
				if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
					return err
				}
				if err := linkOrCopyReadOnly(path, dst); err != nil {
					return err
				}
			}
			// Seal every script file for post-sandbox SHA-256 tamper verification.
			normRel := filepath.ToSlash(dstRel)
			if strings.HasPrefix(normRel, "scripts/") || strings.HasSuffix(normRel, ".py") || strings.HasSuffix(normRel, ".sh") {
				digest, _, err := hashRegularFile(path)
				if err != nil {
					return err
				}
				for _, dst := range []string{agentsDst, claudeDst} {
					sbxRel, _ := filepath.Rel(s.WorkDir, dst)
					s.SealedScripts[filepath.ToSlash(sbxRel)] = digest
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func selectSingleLanguageSkillFile(srcSkillDir, relFromSkill string, isEnglish bool) (targetRel string, include bool) {
	lower := strings.ToLower(relFromSkill)
	switch {
	case strings.HasSuffix(lower, ".en.md"):
		if !isEnglish {
			return "", false
		}
		return relFromSkill[:len(relFromSkill)-len(".en.md")] + ".md", true

	case strings.HasSuffix(lower, ".zh.md"):
		if isEnglish {
			return "", false
		}
		return relFromSkill[:len(relFromSkill)-len(".zh.md")] + ".md", true

	case strings.HasSuffix(lower, ".md"):
		base := relFromSkill[:len(relFromSkill)-len(".md")]
		if isEnglish {
			if _, err := os.Stat(filepath.Join(srcSkillDir, base+".en.md")); err == nil {
				return "", false
			}
		} else {
			if _, err := os.Stat(filepath.Join(srcSkillDir, base+".zh.md")); err == nil {
				return "", false
			}
		}
		return relFromSkill, true

	default:
		return relFromSkill, true
	}
}

// VerifySealedScripts re-computes the SHA-256 of every mounted evaluator/helper script
// inside the sandbox to catch reward-hacking attempts where an agent modifies a check script.
func (s *Sandbox) VerifySealedScripts() error {
	if s == nil {
		return nil
	}
	for relSlash, wantSHA := range s.SealedScripts {
		full := filepath.Join(s.WorkDir, filepath.FromSlash(relSlash))
		gotSHA, _, err := hashRegularFile(full)
		if err != nil || !strings.EqualFold(gotSHA, wantSHA) {
			return fmt.Errorf("%w: %s", ErrSealedScriptTampered, relSlash)
		}
	}
	return nil
}

// HarvestOutputs validates and collects ExpectedOutputs from inside s.WorkDir without following symlinks outside WorkDir.
func (s *Sandbox) HarvestOutputs(contracts []OutputContract, defaultMaxBytes int) (map[string]HarvestedFile, error) {
	if defaultMaxBytes <= 0 {
		defaultMaxBytes = defaultMaxDeliverableBytes
	}
	realWork, err := filepath.EvalSymlinks(s.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox work root: %w", err)
	}
	harvested := make(map[string]HarvestedFile, len(contracts))
	for _, c := range contracts {
		rel, err := cleanRelativePath(c.RelPath)
		if err != nil {
			return nil, err
		}
		target := filepath.Join(realWork, rel)
		linfo, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			if c.Required {
				return nil, fmt.Errorf("%w: %s", ErrMissingDeliverable, filepath.ToSlash(rel))
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return nil, fmt.Errorf("交付产物 %s 不是常规文件（禁止符号链接）", filepath.ToSlash(rel))
		}
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil || !isSubpath(realWork, realTarget) {
			return nil, fmt.Errorf("交付产物 %s 越出沙箱工作根目录", filepath.ToSlash(rel))
		}
		maxBytes := c.MaxBytes
		if maxBytes <= 0 {
			maxBytes = defaultMaxBytes
		}
		if linfo.Size() > int64(maxBytes) {
			return nil, fmt.Errorf("交付产物 %s 体积（%d 字节）超出上限（%d 字节）", filepath.ToSlash(rel), linfo.Size(), maxBytes)
		}
		f, err := os.Open(realTarget)
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
		_ = f.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(data) > maxBytes {
			return nil, fmt.Errorf("交付产物 %s 体积超出上限", filepath.ToSlash(rel))
		}
		sum := sha256.Sum256(data)
		normKey := filepath.ToSlash(rel)
		harvested[normKey] = HarvestedFile{
			RelPath: normKey,
			SHA256:  hex.EncodeToString(sum[:]),
			Size:    len(data),
			Content: data,
		}
	}
	return harvested, nil
}

// Cleanup restores write permissions on read-only 0444 files (required on Windows)
// and deletes the entire transient run directory.
func (s *Sandbox) Cleanup() error {
	if s == nil || strings.TrimSpace(s.RunDir) == "" {
		return nil
	}
	restoreWritableTree(s.RunDir)
	return os.RemoveAll(s.RunDir)
}

func restoreWritableTree(root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(path, 0o700)
		} else {
			_ = os.Chmod(path, 0o600)
		}
		return nil
	})
}

func writeReadOnlyFile(dst string, data []byte) error {
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(dst, 0o444)
}

// linkOrCopyReadOnly attempts a zero-copy hard link only when src is already read-only,
// falling back to a fast read-only copy so chmod 0444 never mutates shared writable files.
func linkOrCopyReadOnly(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	// If source is already read-only (0444), hard-linking is zero-copy and safe across concurrent sandboxes.
	if info.Mode().Perm()&0o222 == 0 {
		if err := os.Link(src, dst); err == nil {
			return nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, 0o444)
}

func cleanRelativePath(raw string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(raw)))
	if cleaned == "" || cleaned == "." || cleaned == ".." || filepath.IsAbs(cleaned) ||
		strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes sandbox directory", raw)
	}
	return cleaned, nil
}

func isSubpath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
