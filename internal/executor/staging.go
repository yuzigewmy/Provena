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
	"slices"
	"strings"
)

const MaxAgentsCoreBytes = 4096

// StagedSandbox describes a materialized transient run directory and sealed script hashes.
type StagedSandbox struct {
	RunDir        string
	WorkDir       string
	SealedScripts map[string]string // abs path inside sandbox -> expected SHA-256 hex
	HostScripts   map[string]string // script filename -> original host path (clean copy for post-run audit)
	InitialFiles  map[string]string // workspace relPath -> initial SHA-256 hex
}

func normalizeWorkflowSkillTemplate(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	for _, suffix := range []string{"_v1", "_v2", "_v3"} {
		s = strings.TrimSuffix(s, suffix)
	}
	if s == "literature" {
		return "literature_review"
	}
	return s
}

// SkillsForWorkflowStep returns the deterministic Skill list for a workflow template/step (§5.2).
func SkillsForWorkflowStep(templateID, stepKey string, hasComplexNetworkDoc bool, isFigureStep bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(names ...string) {
		for _, n := range names {
			if n != "" && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}

	normTemplate := normalizeWorkflowSkillTemplate(templateID)
	switch normTemplate {
	case "topic", "full_research":
		add("research-topic", "working-backwards")
		if stepKey != "" && (strings.Contains(stepKey, "review") || strings.Contains(stepKey, "lit")) {
			add("lit-synthesis", "claim-ledger")
		}
		if stepKey == "manuscript" || stepKey == "draft" {
			add("academic-paper", "section-drafting", "claim-ledger", "manuscript-audit")
		}
	case "literature_review":
		add("lit-synthesis", "claim-ledger")
	case "experiment", "market_research":
		add("experiment-design", "claim-ledger")
	case "paper", "chinese_paper", "humanities_paper", "thesis", "proposal",
		"course_paper", "course_report", "existing_materials":
		add("academic-paper", "section-drafting", "claim-ledger", "manuscript-audit")
	case "math_modeling", "big_data_contest", "patent_disclosure", "software_registration":
		add("contest-and-ip", "publication-figure", "manuscript-audit")
	case "manuscript_review", "automatic_review":
		add("manuscript-audit")
		if stepKey == "revision" {
			add("academic-paper")
		}
	default:
		add("claim-ledger")
	}

	if hasComplexNetworkDoc || strings.Contains(strings.ToLower(templateID), "network") {
		add("complex-networks")
	}
	if isFigureStep || strings.Contains(strings.ToLower(stepKey), "figure") || strings.Contains(strings.ToLower(stepKey), "diagram") {
		add("publication-figure")
	}
	return out
}

// StageSandbox builds data/runs/<runId>/work/ with:
//   - Lean <=4KB AGENTS.md + hardlinked CLAUDE.md (0444)
//   - Single-language on-demand skills in .agents/skills/ & .claude/skills/ (scripts 0444 + SHA-256 sealed)
//   - .provena/{STEP_CONTRACT.md, MANUSCRIPT_BLACKBOARD.json, REVISION_TICKETS.json, verified-sources.json, evidence-metrics.json}
//   - Read-only materials/ (0444 hardlink or PII-masked copy)
//   - Writable workspace/ snapshot and out/ delivery directory
func StageSandbox(runsRoot, repoAgentsDir string, spec TaskSpec) (*StagedSandbox, error) {
	if strings.TrimSpace(runsRoot) == "" {
		return nil, errors.New("runsRoot is required")
	}
	runID := sanitizeSegment(spec.RunID)
	if runID == "" {
		return nil, errors.New("invalid runId for sandbox staging")
	}
	safeRoot := ResolveSpaceSafePath(runsRoot)
	runDir := filepath.Join(safeRoot, runID)
	workDir := filepath.Join(runDir, "work")

	for _, sub := range []string{
		workDir,
		filepath.Join(workDir, ".provena"),
		filepath.Join(workDir, ".agents", "skills"),
		filepath.Join(workDir, ".claude", "skills"),
		filepath.Join(workDir, "materials"),
		filepath.Join(workDir, "workspace"),
		filepath.Join(workDir, "out", "artifacts"),
	} {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return nil, fmt.Errorf("create sandbox dir %s: %w", sub, err)
		}
	}

	staged := &StagedSandbox{
		RunDir:        runDir,
		WorkDir:       workDir,
		SealedScripts: map[string]string{},
		HostScripts:   map[string]string{},
		InitialFiles:  map[string]string{},
	}

	// 1. Lean <=4KB AGENTS.md + hardlink CLAUDE.md (0444).
	agentsContent := loadLeanAgentsCore(repoAgentsDir, spec.Language)
	agentsPath := filepath.Join(workDir, "AGENTS.md")
	if err := writeReadOnlyFile(agentsPath, []byte(agentsContent)); err != nil {
		return nil, err
	}
	claudePath := filepath.Join(workDir, "CLAUDE.md")
	_ = os.Remove(claudePath)
	if err := os.Link(agentsPath, claudePath); err != nil {
		if err := writeReadOnlyFile(claudePath, []byte(agentsContent)); err != nil {
			return nil, err
		}
	}

	// 2. On-demand single-language skills mounted to BOTH .agents/skills and .claude/skills.
	lang := normalizeMountLanguage(spec.Language)
	if repoAgentsDir != "" {
		skillsRoot := filepath.Join(repoAgentsDir, "skills")
		for _, skillName := range spec.Skills {
			skillName = sanitizeSegment(skillName)
			if skillName == "" {
				continue
			}
			srcDir := filepath.Join(skillsRoot, skillName)
			if info, err := os.Stat(srcDir); err != nil || !info.IsDir() {
				continue
			}
			if err := mountSkillDir(srcDir, filepath.Join(workDir, ".agents", "skills", skillName), lang, staged); err != nil {
				return nil, err
			}
			if err := mountSkillDir(srcDir, filepath.Join(workDir, ".claude", "skills", skillName), lang, staged); err != nil {
				return nil, err
			}
		}
	}

	// 3. .provena/ contracts, blackboard, revision tickets, and evidence manifests.
	if strings.TrimSpace(spec.SystemContract) != "" {
		if err := writeReadOnlyFile(filepath.Join(workDir, ".provena", "STEP_CONTRACT.md"), []byte(spec.SystemContract)); err != nil {
			return nil, err
		}
	}
	if len(spec.BlackboardJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(workDir, ".provena", "MANUSCRIPT_BLACKBOARD.json"), spec.BlackboardJSON); err != nil {
			return nil, err
		}
	}
	if len(spec.RevisionTickets) > 0 {
		raw, err := json.MarshalIndent(spec.RevisionTickets, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := writeReadOnlyFile(filepath.Join(workDir, ".provena", "REVISION_TICKETS.json"), raw); err != nil {
			return nil, err
		}
	}
	if len(spec.VerifiedSourcesJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(workDir, ".provena", "verified-sources.json"), spec.VerifiedSourcesJSON); err != nil {
			return nil, err
		}
	}
	if len(spec.EvidenceMetricsJSON) > 0 {
		if err := writeReadOnlyFile(filepath.Join(workDir, ".provena", "evidence-metrics.json"), spec.EvidenceMetricsJSON); err != nil {
			return nil, err
		}
	}

	// 4. Read-only materials/ (0444 hardlink or PII-masked copy).
	for _, mat := range spec.ReadOnlyMaterials {
		rel := cleanSafeRelPath(mat.Name)
		if rel == "" {
			continue
		}
		dest := filepath.Join(workDir, "materials", rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, err
		}
		_ = os.Remove(dest)
		if len(mat.Content) > 0 || mat.SourcePath == "" {
			if err := writeReadOnlyFile(dest, mat.Content); err != nil {
				return nil, err
			}
			continue
		}
		if err := os.Link(mat.SourcePath, dest); err != nil {
			if err := copyFileReadOnly(mat.SourcePath, dest); err != nil {
				return nil, err
			}
		} else {
			_ = os.Chmod(dest, 0o444)
		}
	}

	// 5. Workspace text snapshots.
	for _, wf := range spec.WorkspaceFiles {
		rel := cleanSafeRelPath(wf.Path)
		if rel == "" {
			continue
		}
		dest := filepath.Join(workDir, "workspace", rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, err
		}
		perm := os.FileMode(0o644)
		if spec.Sandbox == SandboxReadOnly {
			perm = 0o444
		}
		if err := os.WriteFile(dest, []byte(wf.Content), perm); err != nil {
			return nil, err
		}
		sum := sha256.Sum256([]byte(wf.Content))
		staged.InitialFiles[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
	}

	return staged, nil
}

// VerifySealedScripts confirms that NO staged evaluation/check script was tampered with
// during the CLI run (AI-Scientist-v3 anti-reward-hacking defense, §3.7).
func (s *StagedSandbox) VerifySealedScripts() error {
	if s == nil {
		return nil
	}
	for absPath, expected := range s.SealedScripts {
		actual, err := hashFileSHA256(absPath)
		if err != nil {
			return fmt.Errorf("%w: %s missing or unreadable (%v)", ErrScriptTampered, filepath.Base(absPath), err)
		}
		if actual != expected {
			return fmt.Errorf("%w: %s modified (expected %s, got %s)", ErrScriptTampered, filepath.Base(absPath), expected[:12], actual[:12])
		}
	}
	return nil
}

// Cleanup removes the transient run directory, restoring write bits on 0444 files first
// so Windows/Unix deletion always succeeds cleanly.
func (s *StagedSandbox) Cleanup() error {
	if s == nil || s.RunDir == "" {
		return nil
	}
	return RemoveSandboxDir(s.RunDir)
}

// RemoveSandboxDir restores write bits before recursively deleting a sandbox directory.
func RemoveSandboxDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			if d.IsDir() {
				_ = os.Chmod(p, 0o700)
			} else {
				_ = os.Chmod(p, 0o600)
			}
		}
		return nil
	})
	return os.RemoveAll(dir)
}

func loadLeanAgentsCore(repoAgentsDir, language string) string {
	var raw []byte
	if repoAgentsDir != "" {
		if data, err := os.ReadFile(filepath.Join(repoAgentsDir, "rules", "AGENTS.md")); err == nil {
			raw = data
		}
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		text = "# Provena 科研写作红线\n- 严禁编造文献、DOI、数据或统计指标；缺口一律标「待补」/ TODO。\n- 交付正文输出到 out/deliverable.md；联网新发现文献写入 out/discovered-citations.json。"
	}
	langNote := ""
	if normalizeMountLanguage(language) == "en" {
		langNote = "\n\n[Language Lock: English only. Write deliverables to out/deliverable.md.]\n"
	} else {
		langNote = "\n\n[单语种锁：中文学术写作。主交付写入 out/deliverable.md，联网新文献写入 out/discovered-citations.json。]\n"
	}
	combined := text + langNote
	if len(combined) > MaxAgentsCoreBytes {
		// Enforce <= 4KB core cap without cutting UTF-8 rune boundaries.
		budget := MaxAgentsCoreBytes - len(langNote)
		if budget < 256 {
			budget = 256
		}
		truncated := text
		for len(truncated) > budget {
			truncated = truncated[:len(truncated)-1]
			for len(truncated) > 0 && (truncated[len(truncated)-1]&0xC0) == 0x80 {
				truncated = truncated[:len(truncated)-1]
			}
		}
		combined = strings.TrimSpace(truncated) + langNote
	}
	return combined
}

func normalizeMountLanguage(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(l, "en") {
		return "en"
	}
	return "zh-CN"
}

func shouldSkipLanguageVariant(fileName, lang string) bool {
	lower := strings.ToLower(fileName)
	if lang == "en" {
		return strings.HasSuffix(lower, "-zh.md") || strings.HasSuffix(lower, "_zh.md") || strings.Contains(lower, "chinese-only")
	}
	return strings.HasSuffix(lower, "-en.md") || strings.HasSuffix(lower, "_en.md") || strings.Contains(lower, "english-only")
}

func mountSkillDir(srcDir, dstDir, lang string, staged *StagedSandbox) error {
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstDir, 0o755)
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if shouldSkipLanguageVariant(d.Name(), lang) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := copyFileReadOnly(p, target); err != nil {
			return err
		}
		// Seal every script under scripts/ with SHA-256 fingerprint for post-run verification.
		slashRel := filepath.ToSlash(rel)
		if strings.HasPrefix(slashRel, "scripts/") || strings.HasSuffix(strings.ToLower(d.Name()), ".py") {
			digest, err := hashFileSHA256(target)
			if err != nil {
				return err
			}
			staged.SealedScripts[target] = digest
			staged.HostScripts[d.Name()] = p
		}
		return nil
	})
}

func writeReadOnlyFile(dest string, data []byte) error {
	_ = os.Chmod(dest, 0o600)
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(dest, 0o444)
}

func copyFileReadOnly(src, dst string) error {
	_ = os.Chmod(dst, 0o600)
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return err
	}
	return os.Chmod(dst, 0o444)
}

func hashFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sanitizeSegment(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func cleanSafeRelPath(raw string) string {
	cleaned := filepath.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	if cleaned == "." || cleaned == "" || filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(cleaned), "/")
	if slices.Contains(parts, "..") {
		return ""
	}
	return cleaned
}
