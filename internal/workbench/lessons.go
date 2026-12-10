package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const lessonsLearnedPath = "research/lessons-learned.md"

// LessonEntry records a solved failure mode / gate repair insight scoped strictly
// to one project's workspace/research/lessons-learned.md (§4.5, anti-poisoning).
type LessonEntry struct {
	Timestamp string `json:"timestamp"`
	Step      string `json:"step"`
	Trigger   string `json:"trigger"`
	Fix       string `json:"fix"`
}

func (s *Store) recordProjectLesson(ctx context.Context, projectID string, entry LessonEntry) error {
	if strings.TrimSpace(entry.Trigger) == "" || strings.TrimSpace(entry.Fix) == "" {
		return nil
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format("2006-01-02 15:04 UTC")
	}
	var existing, baseSHA string
	file, err := s.workspaceFile(ctx, projectID, lessonsLearnedPath)
	if err == nil {
		baseSHA = file.SHA256
		if doc, readErr := s.readWorkspaceDocument(file); readErr == nil {
			existing = doc.Content
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if strings.TrimSpace(existing) == "" {
		existing = "# 项目避坑与经验蒸馏台账（Lessons Learned）\n\n" +
			"> 本文件仅作用于当前项目后续步骤；经研究者人工审核后，可在工作台点击「晋升为全局 Skill 规则」写入 `.agents/skills/`。\n"
	}
	addition := fmt.Sprintf("\n## [%s] %s\n- **触发问题**：%s\n- **有效修复**：%s\n",
		entry.Timestamp, strings.TrimSpace(entry.Step), strings.TrimSpace(entry.Trigger), strings.TrimSpace(entry.Fix))
	updated := strings.TrimRight(existing, "\n") + "\n" + addition
	_, err = s.saveWorkspaceDocument(ctx, projectID, lessonsLearnedPath, baseSHA, updated)
	return err
}

var allowedPromoteSkills = map[string]bool{
	"academic-paper":     true,
	"claim-ledger":       true,
	"complex-networks":   true,
	"contest-and-ip":     true,
	"experiment-design":  true,
	"lit-synthesis":      true,
	"manuscript-audit":   true,
	"publication-figure": true,
	"research-topic":     true,
	"section-drafting":   true,
	"working-backwards":  true,
}

// promoteLessonToGlobalSkill appends a human-approved rule block to a target
// .agents/skills/<skill>/SKILL.md file. Never invoked automatically!
func promoteLessonToGlobalSkill(repoAgentsDir, targetSkill, title, ruleBody string) (string, error) {
	skill := strings.TrimSpace(targetSkill)
	if !allowedPromoteSkills[skill] {
		return "", fmt.Errorf("不支持的目标 Skill：%q", targetSkill)
	}
	title = strings.TrimSpace(title)
	ruleBody = strings.TrimSpace(ruleBody)
	if title == "" || ruleBody == "" {
		return "", errors.New("请提供规则标题与具体内容")
	}
	if len(title) > 160 || len(ruleBody) > 4096 {
		return "", errors.New("晋升规则内容超出长度限制")
	}
	if strings.TrimSpace(repoAgentsDir) == "" {
		return "", errors.New("未找到 .agents 目录路径")
	}
	skillPath := filepath.Join(repoAgentsDir, "skills", skill, "SKILL.md")
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return "", fmt.Errorf("读取目标 Skill 失败：%w", err)
	}
	dateTag := time.Now().UTC().Format("2006-01-02")
	block := fmt.Sprintf("\n\n### [人工晋升经验 · %s] %s\n%s\n", dateTag, title, ruleBody)
	updated := strings.TrimRight(string(raw), "\n") + block
	if err := os.WriteFile(skillPath, []byte(updated), 0o644); err != nil {
		return "", err
	}
	return skillPath, nil
}

func sortedPromoteSkills() []string {
	out := make([]string, 0, len(allowedPromoteSkills))
	for k := range allowedPromoteSkills {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Store) loadProjectLessons(ctx context.Context, projectID string) (string, []LessonEntry, error) {
	file, err := s.workspaceFile(ctx, projectID, lessonsLearnedPath)
	if errors.Is(err, sql.ErrNoRows) {
		return "", []LessonEntry{}, nil
	}
	if err != nil {
		return "", nil, err
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return "", nil, err
	}
	entries := parseLessonEntries(doc.Content)
	return doc.Content, entries, nil
}

func parseLessonEntries(markdown string) []LessonEntry {
	entries := []LessonEntry{}
	var cur *LessonEntry
	for _, rawLine := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "## [") {
			if cur != nil {
				entries = append(entries, *cur)
			}
			rest := strings.TrimPrefix(line, "## [")
			ts, step, _ := strings.Cut(rest, "]")
			cur = &LessonEntry{Timestamp: strings.TrimSpace(ts), Step: strings.TrimSpace(step)}
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(line, "- **触发问题**：") {
			cur.Trigger = strings.TrimSpace(strings.TrimPrefix(line, "- **触发问题**："))
		} else if strings.HasPrefix(line, "- **有效修复**：") {
			cur.Fix = strings.TrimSpace(strings.TrimPrefix(line, "- **有效修复**："))
		}
	}
	if cur != nil {
		entries = append(entries, *cur)
	}
	return entries
}
