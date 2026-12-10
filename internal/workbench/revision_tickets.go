package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"research-agent/internal/executor"
	"research-agent/internal/wordexport"
)

const (
	TicketCategoryProseOnly            = "prose_only"
	TicketCategoryRerunExperiment      = "rerun_experiment"
	TicketCategoryUpdateContractLedger = "update_contract_ledger"
)

var (
	ErrUnbackedExperimentalNumbers = errors.New("改稿步检测到无脚本计算证据支撑的新增或篡改实验数字，门禁已拦截")

	rerunExperimentKeywords = []string{
		"补充实验", "补做实验", "增加实验", "消融实验", "补消融", "补充基线", "基线对比", "零模型", "重跑", "重新计算",
		"统计检验", "显著性检验", "置信区间", "蒙特卡洛", "更大规模", "数据集上验证", "敏感性分析",
		"additional experiment", "more experiments", "ablation", "new baseline", "baseline comparison",
		"null model", "re-run", "rerun", "recompute", "statistical test", "significance test",
		"p-value", "z-score", "confidence interval", "monte carlo", "larger dataset",
	}

	updateLedgerKeywords = []string{
		"收缩主张", "收缩结论", "降级主张", "超出证据", "过度外推", "过度泛化", "适用边界", "局限性说明",
		"证据不足以支撑", "主张账本", "claim-ledger", "claim ledger",
		"overclaim", "narrow the claim", "tone down", "unsupported generalization",
		"exceeds the evidence", "scope boundary", "qualify the conclusion",
	}

	quantitativeMetricCuePattern = regexp.MustCompile(`(?i)(?:\b(?:p|q|r|z|f1|auc|acc|accuracy|precision|recall|rmse|mae|mape|lcc|modularity)\s*[=<>≤≥≈]\s*[+-]?\d+(?:\.\d+)?|[+-]?\d+(?:\.\d+)?\s*±\s*\d+(?:\.\d+)?|\b\d+\.\d+\s*%)`)
	markdownNumericTokenPattern  = regexp.MustCompile(`[+-]?(?:\d+\.\d+|\d+\s*%)(?:[eE][+-]?\d+)?`)
)

// CompileRevisionTickets deterministically compiles raw blind-review findings into FAROS-style
// typed RevisionTickets (`prose_only` | `rerun_experiment` | `update_contract_ledger`) (§5.6 #2).
func CompileRevisionTickets(reviewRunID string, findings []reviewFinding) []executor.RevisionTicket {
	tickets := make([]executor.RevisionTicket, 0, len(findings))
	for idx, f := range findings {
		num := f.Number
		if num <= 0 {
			num = idx + 1
		}
		combined := strings.ToLower(f.Finding + " " + f.Suggestion)
		category := classifyFindingCategory(combined)
		tickets = append(tickets, executor.RevisionTicket{
			TicketID:         fmt.Sprintf("RT-%d", num),
			ReviewRunID:      reviewRunID,
			Category:         category,
			LineRange:        strconv.Itoa(f.Line),
			Summary:          strings.TrimSpace(f.Finding + " → 建议：" + f.Suggestion),
			EvidenceRequired: category == TicketCategoryRerunExperiment,
			RecheckStatus:    "OPEN",
		})
	}
	return tickets
}

func classifyFindingCategory(lowerCombined string) string {
	for _, kw := range rerunExperimentKeywords {
		if strings.Contains(lowerCombined, kw) {
			return TicketCategoryRerunExperiment
		}
	}
	for _, kw := range updateLedgerKeywords {
		if strings.Contains(lowerCombined, kw) {
			return TicketCategoryUpdateContractLedger
		}
	}
	return TicketCategoryProseOnly
}

// ValidateRevisionAgainstTickets enforces the FAROS anti-fabrication rule during manuscript revision (§5.6 #2, §8 W1):
// when `hasScriptOrArtifactEvidence == false` (no real Python computation / CSV / JSON evidence generated in the sandbox),
// the revision MUST NOT invent new quantitative experimental metrics, p-values/z-scores, error bars, or mutate numeric cells in Markdown tables!
func ValidateRevisionAgainstTickets(
	beforeMD, afterMD string,
	tickets []executor.RevisionTicket,
	hasScriptOrArtifactEvidence bool,
) []string {
	if hasScriptOrArtifactEvidence {
		return nil
	}
	var defects []string

	// 1. Check Markdown data table numeric cells: prose_only / unbacked revisions must never alter or fabricate table numbers.
	beforeTableNums := extractMarkdownTableNumbers(beforeMD)
	afterTableNums := extractMarkdownTableNumbers(afterMD)
	for numTok, afterCount := range afterTableNums {
		if afterCount > beforeTableNums[numTok] {
			defects = append(defects, fmt.Sprintf("%s：无脚本计算证据时严禁在实验表格中新增或篡改数值「%s」", ErrUnbackedExperimentalNumbers.Error(), numTok))
			break
		}
	}

	// 2. Check newly introduced quantitative metric expressions (`p < 0.01`, `z = 14.2`, `0.89 ± 0.02`, `94.6%`, decimal metrics)
	//    that did not exist anywhere in beforeMD!
	beforeMetrics := collectQuantitativeTokens(beforeMD)
	for idx, rawLine := range strings.Split(afterMD, "\n") {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "```") {
			continue
		}
		for _, cue := range quantitativeMetricCuePattern.FindAllString(trimmed, -1) {
			normCue := normalizeMetricCue(cue)
			if !beforeMetrics[normCue] {
				defects = append(defects, fmt.Sprintf("第 %d 行（%s）：在无真实脚本/实验产物证据支撑下新增定量统计结果「%s」，请运行脚本生成证据或按 update_contract_ledger 诚实收缩主张边界",
					lineNo, ErrUnbackedExperimentalNumbers.Error(), cue))
				break
			}
		}
		// If any rerun_experiment ticket is active without script evidence, also catch bare novel decimal percentages/metrics!
		if hasRerunExperimentTicket(tickets) {
			for _, decTok := range markdownNumericTokenPattern.FindAllString(trimmed, -1) {
				normDec := strings.ReplaceAll(decTok, " ", "")
				if !beforeMetrics[normDec] {
					defects = append(defects, fmt.Sprintf("第 %d 行（%s）：当前含 rerun_experiment 审稿工单但未运行计算脚本，禁止口头编造新实验数值「%s」",
						lineNo, ErrUnbackedExperimentalNumbers.Error(), normDec))
					break
				}
			}
		}
		if len(defects) >= 5 {
			break
		}
	}

	return defects
}

func hasRerunExperimentTicket(tickets []executor.RevisionTicket) bool {
	for _, t := range tickets {
		if t.Category == TicketCategoryRerunExperiment || t.EvidenceRequired {
			return true
		}
	}
	return false
}

func extractMarkdownTableNumbers(md string) map[string]int {
	counts := make(map[string]int)
	numRe := regexp.MustCompile(`[+-]?\d+(?:\.\d+)?%?`)
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			continue
		}
		// Ignore separator rows like |---|---|
		stripped := strings.Trim(line, "|-: \t")
		if stripped == "" {
			continue
		}
		for _, tok := range numRe.FindAllString(line, -1) {
			counts[tok]++
		}
	}
	return counts
}

func collectQuantitativeTokens(md string) map[string]bool {
	out := make(map[string]bool)
	for _, cue := range quantitativeMetricCuePattern.FindAllString(md, -1) {
		out[normalizeMetricCue(cue)] = true
	}
	for _, dec := range markdownNumericTokenPattern.FindAllString(md, -1) {
		out[strings.ReplaceAll(dec, " ", "")] = true
	}
	return out
}

func normalizeMetricCue(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), ""))
}

func (s *Store) revisionTicketsPath(projectID, reviewRunID string) string {
	dataRoot := filepath.Dir(s.objectsDir)
	return filepath.Join(dataRoot, "revision-tickets", sanitizePathToken(projectID), sanitizePathToken(reviewRunID)+".json")
}

func (s *Store) SaveRevisionTickets(projectID, reviewRunID string, tickets []executor.RevisionTicket) error {
	if s == nil || projectID == "" || reviewRunID == "" {
		return nil
	}
	dst := s.revisionTicketsPath(projectID, reviewRunID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(tickets, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append(raw, '\n'), 0o600)
}

func (s *Store) LoadRevisionTickets(projectID, reviewRunID string) []executor.RevisionTicket {
	if s == nil || projectID == "" || reviewRunID == "" {
		return nil
	}
	raw, err := os.ReadFile(s.revisionTicketsPath(projectID, reviewRunID))
	if err != nil {
		return nil
	}
	var out []executor.RevisionTicket
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func (s *Store) handleGetReviewTickets(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.PathValue("id"))
	reviewID := strings.TrimSpace(r.PathValue("reviewId"))
	if _, err := s.getProject(r.Context(), projectID); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	} else if err != nil {
		writeStoreError(w, "load project for review tickets", err)
		return
	}
	tickets := s.LoadRevisionTickets(projectID, reviewID)
	if len(tickets) == 0 {
		// Derive on the fly from persisted review_findings or automatic_reviews if available!
		tickets = s.deriveTicketsFromStoredReview(r.Context(), projectID, reviewID)
		if len(tickets) > 0 {
			_ = s.SaveRevisionTickets(projectID, reviewID, tickets)
		}
	}
	if tickets == nil {
		tickets = []executor.RevisionTicket{}
	}
	writeJSON(w, http.StatusOK, struct {
		ProjectID string                    `json:"projectId"`
		ReviewID  string                    `json:"reviewId"`
		Tickets   []executor.RevisionTicket `json:"tickets"`
	}{
		ProjectID: projectID,
		ReviewID:  reviewID,
		Tickets:   tickets,
	})
}

func (s *Store) deriveTicketsFromStoredReview(ctx context.Context, projectID, reviewID string) []executor.RevisionTicket {
	var findingsJSON string
	if err := s.db.QueryRowContext(ctx, `SELECT review_findings FROM tasks WHERE project_id = ? AND task_id = ?`,
		projectID, reviewID).Scan(&findingsJSON); err == nil && findingsJSON != "" && findingsJSON != "[]" {
		var findings []reviewFinding
		if json.Unmarshal([]byte(findingsJSON), &findings) == nil && len(findings) > 0 {
			return CompileRevisionTickets(reviewID, findings)
		}
	}
	var roundsJSON string
	if err := s.db.QueryRowContext(ctx, `SELECT rounds_json FROM automatic_reviews WHERE project_id = ? AND task_id = ?`,
		projectID, reviewID).Scan(&roundsJSON); err == nil && roundsJSON != "" {
		var rounds []automaticReviewRound
		if json.Unmarshal([]byte(roundsJSON), &rounds) == nil && len(rounds) > 0 {
			last := rounds[len(rounds)-1]
			return CompileRevisionTickets(reviewID, last.Findings)
		}
	}
	return nil
}

type exportDocxDiffRequest struct {
	BeforeVersionID string `json:"beforeVersionId,omitempty"`
	AfterVersionID  string `json:"afterVersionId,omitempty"`
	Path            string `json:"path,omitempty"`
	ReviewID        string `json:"reviewId,omitempty"`
	Author          string `json:"author,omitempty"`
}

func (s *Store) handleExportDocxDiff(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	projectID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.getProject(ctx, projectID); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	} else if err != nil {
		writeStoreError(w, "load project for docx diff", err)
		return
	}

	var input exportDocxDiffRequest
	if r.ContentLength > 0 {
		if !readJSON(w, r, &input, 16<<10) {
			return
		}
	}

	beforeDoc, afterDoc, resolvedReviewID, err := s.resolveDocxDiffVersions(ctx, projectID, input)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到可对比的两个稿件版本。")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "DIFF_SOURCE_UNAVAILABLE", err.Error())
		return
	}

	var comments []wordexport.TrackComment
	if resolvedReviewID != "" {
		tickets := s.LoadRevisionTickets(projectID, resolvedReviewID)
		if len(tickets) == 0 {
			tickets = s.deriveTicketsFromStoredReview(ctx, projectID, resolvedReviewID)
		}
		for _, tk := range tickets {
			ln, _ := strconv.Atoi(strings.Split(tk.LineRange, "-")[0])
			comments = append(comments, wordexport.TrackComment{
				TicketID: tk.TicketID,
				Category: tk.Category,
				Line:     ln,
				Author:   "Provena Reviewer",
				Text:     tk.Summary,
			})
		}
	}

	docxBytes, err := wordexport.ExportTrackChangesDOCX(beforeDoc.Content, afterDoc.Content, wordexport.TrackChangesOptions{
		Author:    input.Author,
		Timestamp: time.Now().UTC(),
		Comments:  comments,
	})
	if err != nil {
		writeStoreError(w, "generate OOXML track-changes docx", err)
		return
	}

	baseName := strings.TrimSuffix(path.Base(afterDoc.Path), path.Ext(afterDoc.Path))
	if baseName == "" || baseName == "." {
		baseName = "manuscript"
	}
	filename := baseName + "-track-changes.docx"

	w.Header().Set("Content-Type", wordContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("X-Before-Version-Id", beforeDoc.VersionID)
	w.Header().Set("X-After-Version-Id", afterDoc.VersionID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(docxBytes)
}

func (s *Store) resolveDocxDiffVersions(
	ctx context.Context,
	projectID string,
	in exportDocxDiffRequest,
) (beforeDoc, afterDoc WorkspaceDocument, reviewID string, err error) {
	reviewID = strings.TrimSpace(in.ReviewID)
	beforeID := strings.TrimSpace(in.BeforeVersionID)
	afterID := strings.TrimSpace(in.AfterVersionID)

	// 1. Explicit pair of version IDs.
	if beforeID != "" && afterID != "" {
		bf, err := s.workspaceVersion(ctx, projectID, beforeID)
		if err != nil {
			return WorkspaceDocument{}, WorkspaceDocument{}, "", err
		}
		af, err := s.workspaceVersion(ctx, projectID, afterID)
		if err != nil {
			return WorkspaceDocument{}, WorkspaceDocument{}, "", err
		}
		bd, err := s.readWorkspaceDocument(bf)
		if err != nil {
			return WorkspaceDocument{}, WorkspaceDocument{}, "", err
		}
		ad, err := s.readWorkspaceDocument(af)
		if err != nil {
			return WorkspaceDocument{}, WorkspaceDocument{}, "", err
		}
		return bd, ad, reviewID, nil
	}

	// 2. If reviewID points to an automatic_reviews record, compare its source_version_id -> working_version_id!
	if reviewID != "" {
		var srcVer, workVer string
		if qErr := s.db.QueryRowContext(ctx, `SELECT source_version_id, working_version_id
			FROM automatic_reviews WHERE project_id = ? AND task_id = ?`, projectID, reviewID).Scan(&srcVer, &workVer); qErr == nil && srcVer != "" && workVer != "" {
			in.BeforeVersionID = srcVer
			in.AfterVersionID = workVer
			return s.resolveDocxDiffVersions(ctx, projectID, in)
		}
	}

	// 3. If a workspace file path is given, pick its latest two versions (or duplicate if only 1 version exists).
	targetPath := strings.TrimSpace(in.Path)
	if targetPath == "" {
		// Check latest automatic review first; otherwise latest modified markdown file with >= 2 versions.
		var autoTaskID, srcVer, workVer string
		if qErr := s.db.QueryRowContext(ctx, `SELECT task_id, source_version_id, working_version_id
			FROM automatic_reviews WHERE project_id = ? AND source_version_id <> working_version_id
			ORDER BY rowid DESC LIMIT 1`, projectID).Scan(&autoTaskID, &srcVer, &workVer); qErr == nil {
			if reviewID == "" {
				reviewID = autoTaskID
			}
			in.BeforeVersionID = srcVer
			in.AfterVersionID = workVer
			in.ReviewID = reviewID
			return s.resolveDocxDiffVersions(ctx, projectID, in)
		}
		_ = s.db.QueryRowContext(ctx, `SELECT path FROM workspace_versions
			WHERE project_id = ? AND (LOWER(path) LIKE '%.md' OR LOWER(path) LIKE '%.markdown')
			GROUP BY path HAVING COUNT(*) >= 2 ORDER BY MAX(ordinal) DESC LIMIT 1`, projectID).Scan(&targetPath)
	}

	if targetPath == "" {
		return WorkspaceDocument{}, WorkspaceDocument{}, "", errors.New("请指定 beforeVersionId 与 afterVersionId，或先对同一 Markdown 稿件保存至少两个版本")
	}

	versions, err := s.listWorkspaceFiles(ctx, projectID, targetPath, "", "", 0, 2)
	if err != nil {
		return WorkspaceDocument{}, WorkspaceDocument{}, "", err
	}
	if len(versions) < 2 {
		return WorkspaceDocument{}, WorkspaceDocument{}, "", fmt.Errorf("稿件 %s 尚不足两个历史版本可供修订对比", targetPath)
	}
	// listWorkspaceFiles returns newest first: versions[0] is after, versions[1] is before.
	slices.Reverse(versions)
	bd, err := s.readWorkspaceDocument(versions[0])
	if err != nil {
		return WorkspaceDocument{}, WorkspaceDocument{}, "", err
	}
	ad, err := s.readWorkspaceDocument(versions[1])
	if err != nil {
		return WorkspaceDocument{}, WorkspaceDocument{}, "", err
	}
	return bd, ad, reviewID, nil
}
