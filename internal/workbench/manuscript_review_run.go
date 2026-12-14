package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"research-agent/internal/executor"
	"research-agent/internal/inference"
)

//go:embed prompts/manuscript_review.md
var manuscriptReviewPrompt string

const maxReviewSourceBytes = 5 << 20

var errManuscriptReviewOutput = errors.New("model returned an invalid review")

type reviewFinding struct {
	Number     int            `json:"number"`
	Line       int            `json:"line"`
	Quote      string         `json:"quote"`
	Severity   string         `json:"severity"`
	Finding    string         `json:"finding"`
	Suggestion string         `json:"suggestion"`
	Edit       *selectionEdit `json:"edit,omitempty"`
}

type modelReview struct {
	Score          *int            `json:"score"`
	Recommendation string          `json:"recommendation"`
	Summary        string          `json:"summary"`
	Findings       []reviewFinding `json:"findings"`
}

var reviewRecommendations = map[string]string{"ACCEPT": "建议接收", "REVISE": "建议修改后再审", "REJECT": "建议退稿"}
var reviewSeverities = map[string]string{"major": "主要问题", "minor": "次要问题"}

type reviewPerspectiveSpec struct {
	prefixes []string
	label    string
	guidance string
}

var reviewPerspectiveSpecs = []reviewPerspectiveSpec{
	{
		prefixes: []string{"[视角:方法与统计]", "[Perspective: Methodology & Statistics]"},
		label:    "方法与统计盲审",
		guidance: "当前采用「方法与统计」单一独立盲审视角：重点核查实验/调研设计、对照公平性、样本偏差、数据泄露、统计检验前提、不确定性披露以及正文与表格数值口径一致性；避免泛泛评论文字润色。",
	},
	{
		prefixes: []string{"[视角:文献与贡献]", "[Perspective: Literature & Contribution]"},
		label:    "文献与贡献盲审",
		guidance: "当前采用「文献与贡献」单一独立盲审视角：重点核查文献脉络是否遗漏关键流派、基线方法是否过时或比较不公平、核心创新边界是否超出证据支撑，以及引用与主张的对应性。",
	},
	{
		prefixes: []string{"[视角:逻辑与叙事]", "[Perspective: Logic & Narrative]"},
		label:    "逻辑与叙事盲审",
		guidance: "当前采用「逻辑与叙事」单一独立盲审视角：重点核查“研究问题—方法—证据—结论—局限”的推理链条断层、摘要与正文结论一致性及结构冗余；注意不要为追求文字平滑而稀释可检验的锋利主张。",
	},
	{
		prefixes: []string{"[视角:红队证伪]", "[Perspective: Red-Team Falsification]"},
		label:    "红队证伪盲审",
		guidance: "当前采用「红队证伪」单一独立盲审视角：假设本稿被拒稿，主动寻找最致命的替代解释、反例与边界外推风险，并对每个 major 发现给出成本最低的最小补救或证伪检验方案。",
	},
}

func reviewPerspectiveGuidance(target string) (string, string) {
	trimmed := strings.TrimSpace(target)
	for _, spec := range reviewPerspectiveSpecs {
		for _, prefix := range spec.prefixes {
			if strings.HasPrefix(trimmed, prefix) {
				return spec.label, spec.guidance
			}
		}
	}
	return "", ""
}

func (s *Store) generateManuscriptReview(ctx context.Context, model *inference.Client, projectID string, task Task) (taskResult, error) {
	file, err := s.workspaceVersion(ctx, projectID, task.reviewVersionID)
	if err != nil {
		return taskResult{}, err
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return taskResult{}, err
	}
	lines := strings.Split(doc.Content, "\n")
	perspectiveLabel, perspectiveGuidance := reviewPerspectiveGuidance(task.Instruction)
	prompt := manuscriptReviewPrompt
	if perspectiveGuidance != "" {
		prompt = manuscriptReviewPrompt + "\n\n" + perspectiveGuidance
	}
	input := fmt.Sprintf("投稿目标：%q\n\n以下是本轮固定版本的稿件正文，每行开头为稿件行号。\n%s", task.Instruction, numberedManuscript(lines))
	var output string
	var adversarialLine string
	if bridge := s.ExecutorBridge(); bridge != nil && bridge.HasConfiguredRoute(ctx, projectID, executor.RoleBlindReview) {
		waived := strings.Contains(task.Instruction, "[same_model_waived]")
		genModel := s.getWorkspaceGeneratorModel(ctx, file.VersionID)
		if genModel == "" {
			if _, _, execModel, execOK := bridge.ResolveRoleModel(ctx, projectID, executor.RoleWorkflowExecute); execOK {
				genModel = execModel
			}
		}
		res, execErr := bridge.RunTaskWithGate(ctx, executor.TaskSpec{
			RunID:            task.TaskID,
			ProjectID:        projectID,
			Role:             executor.RoleBlindReview,
			ForbidModelID:    genModel,
			WaiveAdversarial: waived,
			AllowWebSearch:   true,
			Skills:           executor.SkillsForWorkflowStep("manuscript_review", "review", false, false),
			SystemContract:   prompt,
			UserPrompt:       input,
			Sandbox:          executor.SandboxReadOnly,
			MaxOutputBytes:   planMaxSize,
		}, func(_ context.Context, _ *executor.StagedSandbox, r *executor.ExecResult) (string, error) {
			var probe modelReview
			if uErr := json.Unmarshal([]byte(extractJSONBlock(r.Deliverable)), &probe); uErr != nil || probe.Score == nil ||
				*probe.Score < 0 || *probe.Score > 100 || reviewRecommendations[probe.Recommendation] == "" ||
				strings.TrimSpace(probe.Summary) == "" || !validateReviewFindings(probe.Findings, lines) {
				return "评审 JSON 格式、评分范围或原文引用行号校验未通过，请严格输出合法 JSON（包含 score、recommendation、summary 与逐行精准 quote 的 findings）。", errManuscriptReviewOutput
			}
			r.Deliverable = extractJSONBlock(r.Deliverable)
			return "", nil
		})
		if execErr != nil {
			return taskResult{}, execErr
		}
		output = res.Deliverable
		if res.AdversarialStatus == executor.AdversarialSameWaived {
			adversarialLine = "- 对抗审稿标记：`same_model_waived`（同模型临时放行）\n"
		} else if res.AdversarialStatus == executor.AdversarialHeterogeneous {
			adversarialLine = fmt.Sprintf("- 对抗审稿标记：`heterogeneous_verified`（评审模型 `%s` ≠ 生成模型 `%s`）\n", res.ResolvedModel, genModel)
		}
	} else {
		output, err = streamTaskMarkdown(ctx, model, prompt, input)
		if err != nil {
			return taskResult{}, err
		}
	}
	var review modelReview
	if err := json.Unmarshal([]byte(output), &review); err != nil || review.Score == nil || *review.Score < 0 || *review.Score > 100 ||
		reviewRecommendations[review.Recommendation] == "" || strings.TrimSpace(review.Summary) == "" || !validateReviewFindings(review.Findings, lines) {
		return taskResult{}, errManuscriptReviewOutput
	}
	// FAROS Feedback Compiler: compile findings into strongly-typed RevisionTickets (§5.6).
	if len(review.Findings) > 0 {
		tickets := compileRevisionTicketsForRun(task.TaskID, review.Findings)
		_ = s.saveRevisionTickets(ctx, projectID, task.TaskID, tickets)
	}
	for _, finding := range review.Findings {
		if finding.Severity == "major" && review.Recommendation == "ACCEPT" {
			review.Recommendation = "REVISE"
		}
	}
	var report strings.Builder
	perspectiveLine := ""
	if perspectiveLabel != "" {
		perspectiveLine = fmt.Sprintf("- 审稿视角：%s\n", perspectiveLabel)
	}
	fmt.Fprintf(&report, "# 投稿模拟评审\n\n- 投稿目标：%s\n%s%s- 稿件 SHA-256：`%s`\n- 模拟评分：%d / 100\n- 模拟结论：%s\n\n## 总体判断\n\n%s\n\n## 修改建议\n\n",
		task.Instruction, perspectiveLine, adversarialLine, file.SHA256, *review.Score, reviewRecommendations[review.Recommendation], review.Summary)
	if len(review.Findings) == 0 {
		report.WriteString("本轮未列出具体修改事项。\n")
	}
	for _, finding := range review.Findings {
		fmt.Fprintf(&report, "### %d. 第 %d 行 · %s\n\n> %s\n\n%s\n\n修改建议：%s\n\n",
			finding.Number, finding.Line, reviewSeverities[finding.Severity], finding.Quote, finding.Finding, finding.Suggestion)
	}
	return taskResult{markdown: report.String(), findings: review.Findings}, nil
}

func numberedManuscript(lines []string) string {
	var numbered strings.Builder
	for index, line := range lines {
		fmt.Fprintf(&numbered, "%d\t%s\n", index+1, line)
	}
	return numbered.String()
}

func validateReviewFindings(findings []reviewFinding, lines []string) bool {
	if findings == nil || len(findings) > 12 {
		return false
	}
	for i := range findings {
		finding := &findings[i]
		finding.Number, finding.Edit = i+1, nil
		if finding.Line < 1 || finding.Line > len(lines) || reviewSeverities[finding.Severity] == "" ||
			strings.TrimSpace(finding.Quote) == "" || utf8.RuneCountInString(finding.Quote) > 200 ||
			!strings.Contains(strings.TrimSuffix(lines[finding.Line-1], "\r"), finding.Quote) ||
			strings.TrimSpace(finding.Finding) == "" || strings.TrimSpace(finding.Suggestion) == "" {
			return false
		}
	}
	return true
}

func extractJSONBlock(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			trimmed = trimmed[nl+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
		trimmed = strings.TrimSpace(trimmed)
	}
	if start := strings.IndexByte(trimmed, '{'); start >= 0 {
		if end := strings.LastIndexByte(trimmed, '}'); end > start {
			return strings.TrimSpace(trimmed[start : end+1])
		}
	}
	return trimmed
}
