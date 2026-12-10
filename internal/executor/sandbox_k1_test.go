package executor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func countHanRunes(s string) int {
	n := 0
	for _, r := range s {
		if r >= '\u4e00' && r <= '\u9fff' {
			n++
		}
	}
	return n
}

func TestCompactCoreAgentsRulesAndSingleLanguageSkillMounting(t *testing.T) {
	repoAgentsRoot, err := filepath.Abs(filepath.Join("..", "..", ".agents"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify both zh-CN and en resident core AGENTS files exist and strictly obey <= 4 KB budget.
	for _, rel := range []string{"rules/AGENTS.md", "rules/AGENTS.en.md"} {
		raw, readErr := os.ReadFile(filepath.Join(repoAgentsRoot, filepath.FromSlash(rel)))
		if readErr != nil {
			t.Fatalf("read %s: %v", rel, readErr)
		}
		if len(raw) == 0 || len(raw) > MaxCoreAgentsMarkdownBytes {
			t.Fatalf("%s byte length = %d, want 1..%d", rel, len(raw), MaxCoreAgentsMarkdownBytes)
		}
	}

	skillsToMount := []string{"academic-paper", "section-drafting", "lit-synthesis", "publication-figure", "manuscript-audit"}

	// 2. Mount an English project sandbox -> pure English AGENTS.md & SKILL.md, zero Chinese crosstalk, zero *.en.md leftover files.
	enSbx, err := MaterializeSandbox(SandboxConfig{
		RunsRootDir: filepath.Join(t.TempDir(), "runs"),
		AgentsRoot:  repoAgentsRoot,
	}, TaskSpec{
		RunID:    "run_k1_lang_en",
		Language: "en",
		Skills:   skillsToMount,
		Sandbox:  SandboxWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("MaterializeSandbox(en) failed: %v", err)
	}
	t.Cleanup(func() { _ = enSbx.Cleanup() })

	enAgentsRaw, err := os.ReadFile(filepath.Join(enSbx.WorkDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if han := countHanRunes(string(enAgentsRaw)); han != 0 {
		t.Fatalf("expected pure English AGENTS.md with 0 Chinese chars, got %d", han)
	}
	for _, sk := range skillsToMount {
		skillMD, readErr := os.ReadFile(filepath.Join(enSbx.WorkDir, ".agents", "skills", sk, "SKILL.md"))
		if readErr != nil {
			t.Fatalf("missing mounted English SKILL.md for %s: %v", sk, readErr)
		}
		if han := countHanRunes(string(skillMD)); han != 0 {
			t.Fatalf("expected pure English %s/SKILL.md with 0 Chinese chars, got %d", sk, han)
		}
		if _, dupErr := os.Stat(filepath.Join(enSbx.WorkDir, ".agents", "skills", sk, "SKILL.en.md")); !os.IsNotExist(dupErr) {
			t.Fatalf("expected SKILL.en.md not to be mounted alongside SKILL.md for %s", sk)
		}
	}
	enGenreRaw, err := os.ReadFile(filepath.Join(enSbx.WorkDir, ".agents", "skills", "academic-paper", "references", "genre-specs.md"))
	if err != nil || countHanRunes(string(enGenreRaw)) != 0 {
		t.Fatalf("expected pure English genre-specs.md in English sandbox (err=%v)", err)
	}

	// 3. Mount a Chinese project sandbox -> Chinese AGENTS.md & SKILL.md, zero *.en.md files mounted.
	zhSbx, err := MaterializeSandbox(SandboxConfig{
		RunsRootDir: filepath.Join(t.TempDir(), "runs"),
		AgentsRoot:  repoAgentsRoot,
	}, TaskSpec{
		RunID:    "run_k1_lang_zh",
		Language: "zh-CN",
		Skills:   skillsToMount,
		Sandbox:  SandboxWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("MaterializeSandbox(zh-CN) failed: %v", err)
	}
	t.Cleanup(func() { _ = zhSbx.Cleanup() })

	zhAgentsRaw, err := os.ReadFile(filepath.Join(zhSbx.WorkDir, "AGENTS.md"))
	if err != nil || !strings.Contains(string(zhAgentsRaw), "核心科研执行红线") {
		t.Fatalf("expected Chinese AGENTS.md in zh-CN sandbox")
	}
	for _, sk := range skillsToMount {
		skillMD, readErr := os.ReadFile(filepath.Join(zhSbx.WorkDir, ".claude", "skills", sk, "SKILL.md"))
		if readErr != nil {
			t.Fatalf("missing mounted Chinese .claude SKILL.md for %s: %v", sk, readErr)
		}
		if countHanRunes(string(skillMD)) < 20 {
			t.Fatalf("expected Chinese content in %s/SKILL.md", sk)
		}
		if _, dupErr := os.Stat(filepath.Join(zhSbx.WorkDir, ".claude", "skills", sk, "SKILL.en.md")); !os.IsNotExist(dupErr) {
			t.Fatalf("expected SKILL.en.md to be excluded from zh-CN sandbox for %s", sk)
		}
	}
}
