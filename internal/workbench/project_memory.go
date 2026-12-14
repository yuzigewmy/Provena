package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"research-agent/internal/literature"
)

const (
	projectMemoryBriefMaxRunes = 800
	projectMemoryMaxExpLogs    = 20
)

type projectNextAction struct {
	Kind         string `json:"kind"`
	RunID        string `json:"runId,omitempty"`
	VersionID    string `json:"versionId,omitempty"`
	Path         string `json:"path,omitempty"`
	SourceLinkID string `json:"sourceLinkId,omitempty"`
	Line         int    `json:"line,omitempty"`
	Reason       string `json:"reason"`
}

type ProjectMemorySummary struct {
	Project                  projectMemoryMeta            `json:"project"`
	NextAction               *projectNextAction           `json:"nextAction,omitempty"`
	ReviewDefaults           *projectReviewDefaults       `json:"reviewDefaults,omitempty"`
	ResearchBrief            *projectMemoryBrief          `json:"researchBrief,omitempty"`
	ClaimLedger              *projectClaimLedgerSummary   `json:"claimLedger,omitempty"`
	MethodologyFiles         []projectMethodologyFile     `json:"methodologyFiles,omitempty"`
	VerifiedCitationCount    int                          `json:"verifiedCitationCount"`
	CompletedComparisonCount int                          `json:"completedComparisonCount"`
	LatestWorkflow           *projectMemoryWorkflow       `json:"latestWorkflow,omitempty"`
	EvidenceChain            []projectEvidenceChain       `json:"evidenceChain"`
	AffectedClaims           []projectAffectedClaim       `json:"affectedClaims"`
	MissingEvidenceFiles     []projectMissingEvidenceFile `json:"missingEvidenceFiles"`
	ExperimentLogs           []projectExperimentLog       `json:"experimentLogs"`
}

type projectExperimentLog struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	InputPath   string `json:"inputPath,omitempty"`
	InputSHA256 string `json:"inputSha256,omitempty"`
	Metric      string `json:"metric"`
	ExitCode    *int   `json:"exitCode,omitempty"`
	CreatedAt   string `json:"createdAt"`
	FinishedAt  string `json:"finishedAt,omitempty"`
}

type projectAffectedClaim struct {
	Kind                string `json:"kind"`
	LinkID              string `json:"linkId"`
	ManuscriptPath      string `json:"manuscriptPath"`
	ManuscriptVersionID string `json:"manuscriptVersionId"`
	SelectedText        string `json:"selectedText"`
	SourceSummary       string `json:"sourceSummary"`
	ImpactReason        string `json:"impactReason"`
	SuggestedAction     string `json:"suggestedAction"`
}

type projectMissingEvidenceFile struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId"`
	SHA256    string `json:"sha256"`
	Size      int    `json:"size"`
	UpdatedAt string `json:"updatedAt"`
	Reason    string `json:"reason"`
}

type projectMemoryMeta struct {
	ProjectID    string `json:"projectId"`
	Title        string `json:"title"`
	DisplayName  string `json:"displayName,omitempty"`
	TemplateID   string `json:"templateId"`
	Status       string `json:"status"`
	Revision     int    `json:"revision"`
	Goal         string `json:"goal,omitempty"`
	Deliverables string `json:"deliverables,omitempty"`
}

type projectMemoryBrief struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId"`
	SHA256    string `json:"sha256"`
	UpdatedAt string `json:"updatedAt"`
	Excerpt   string `json:"excerpt"`
	Truncated bool   `json:"truncated"`
}

type projectMemoryWorkflow struct {
	RunID          string `json:"runId"`
	WorkflowKey    string `json:"workflowKey"`
	Status         string `json:"status"`
	CreatedAt      string `json:"createdAt"`
	TotalSteps     int    `json:"totalSteps"`
	SucceededSteps int    `json:"succeededSteps"`
}

type projectEvidenceChain struct {
	Kind                string `json:"kind"`
	LinkID              string `json:"linkId"`
	ManuscriptPath      string `json:"manuscriptPath"`
	ManuscriptVersionID string `json:"manuscriptVersionId"`
	ManuscriptOutdated  bool   `json:"manuscriptOutdated"`
	SelectedText        string `json:"selectedText"`
	SourceSummary       string `json:"sourceSummary"`
	SourceChanged       bool   `json:"sourceChanged"`
	TaskID              string `json:"taskId,omitempty"`
	Metric              string `json:"metric,omitempty"`
	Value               string `json:"value,omitempty"`
	SourcePath          string `json:"sourcePath,omitempty"`
	SourceVersionID     string `json:"sourceVersionId,omitempty"`
	SourceSHA256        string `json:"sourceSha256,omitempty"`
	MaterialID          string `json:"materialId,omitempty"`
	MaterialName        string `json:"materialName,omitempty"`
	Page                int    `json:"page,omitempty"`
	Quote               string `json:"quote,omitempty"`
	CitationDOI         string `json:"citationDoi,omitempty"`
	CitationTitle       string `json:"citationTitle,omitempty"`
}

func (s *Store) registerProjectMemory(mux *http.ServeMux) {
	mux.HandleFunc("GET "+projectsPath+"/{id}/memory-summary", s.handleProjectMemorySummary)
	mux.HandleFunc(projectsPath+"/{id}/memory-summary", methodNotAllowed("GET, HEAD"))
}

func truncateRunes(text string, limit int) (string, bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	count := 0
	for idx := range text {
		if count == limit {
			return text[:idx], true
		}
		count++
	}
	return text, false
}

func (s *Store) projectMemorySummary(ctx context.Context, projectID string) (ProjectMemorySummary, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	defer tx.Rollback()

	project, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE project_id = ?`, projectID))
	if err != nil {
		return ProjectMemorySummary{}, err
	}

	summary := ProjectMemorySummary{
		Project: projectMemoryMeta{
			ProjectID:    project.ProjectID,
			Title:        project.Title,
			DisplayName:  project.DisplayName,
			TemplateID:   project.TemplateID,
			Status:       project.Status,
			Revision:     project.Revision,
			Goal:         project.Goal,
			Deliverables: project.Deliverables,
		},
		EvidenceChain:        make([]projectEvidenceChain, 0),
		AffectedClaims:       make([]projectAffectedClaim, 0),
		MissingEvidenceFiles: make([]projectMissingEvidenceFile, 0),
		ExperimentLogs:       make([]projectExperimentLog, 0),
	}

	if project.TemplateID == "automatic_review" {
		defaults, readErr := readProjectReviewDefaultsQuery(ctx, tx, projectID)
		if readErr != nil {
			return ProjectMemorySummary{}, readErr
		}
		summary.ReviewDefaults = &defaults
	}

	if briefFile, err := currentWorkspaceFile(ctx, tx, projectID, "research/brief.md"); err == nil {
		if doc, readErr := s.readWorkspaceDocument(briefFile); readErr == nil {
			excerpt, truncated := truncateRunes(doc.Content, projectMemoryBriefMaxRunes)
			summary.ResearchBrief = &projectMemoryBrief{
				Path:      briefFile.Path,
				VersionID: briefFile.VersionID,
				SHA256:    briefFile.SHA256,
				UpdatedAt: briefFile.CreatedAt,
				Excerpt:   excerpt,
				Truncated: truncated,
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ProjectMemorySummary{}, err
	}

	if ledger, ledgerErr := s.readProjectClaimLedger(ctx, tx, projectID); ledgerErr == nil {
		summary.ClaimLedger = ledger
	} else {
		return ProjectMemorySummary{}, ledgerErr
	}
	if methodFiles, mfErr := readProjectMethodologyFilesForProject(ctx, tx, project); mfErr == nil {
		summary.MethodologyFiles = methodFiles
	} else {
		return ProjectMemorySummary{}, mfErr
	}

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM literature_citations WHERE project_id = ?`, projectID).
		Scan(&summary.VerifiedCitationCount); err != nil {
		return ProjectMemorySummary{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE project_id = ? AND kind = ? AND status = 'SUCCEEDED'`,
		projectID, experimentComparisonTask).Scan(&summary.CompletedComparisonCount); err != nil {
		return ProjectMemorySummary{}, err
	}

	var wf projectMemoryWorkflow
	var wfOptionsJSON string
	err = tx.QueryRowContext(ctx, `SELECT run_id, workflow_key, status, created_at, COALESCE(options_json, '') FROM workflow_runs
		WHERE project_id = ? ORDER BY ordinal DESC LIMIT 1`, projectID).
		Scan(&wf.RunID, &wf.WorkflowKey, &wf.Status, &wf.CreatedAt, &wfOptionsJSON)
	if err == nil {
		stages := workflowStagesForRun(wf.WorkflowKey, wfOptionsJSON)
		runCfg := parseWorkflowRunConfig(wfOptionsJSON)
		totalSteps := 0
		for _, st := range stages {
			if !slices.Contains(runCfg.SkippedSteps, st.key) {
				totalSteps++
			}
		}
		var succeededSteps int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT workflow_step)
			FROM tasks WHERE project_id = ? AND workflow_run_id = ? AND workflow_superseded = 0 AND status = 'SUCCEEDED'`,
			projectID, wf.RunID).Scan(&succeededSteps); err != nil {
			return ProjectMemorySummary{}, err
		}
		if totalSteps == 0 {
			totalSteps = max(succeededSteps, 1)
		}
		wf.TotalSteps = totalSteps
		wf.SucceededSteps = succeededSteps
		wf.Status = workflowRunStatus(wf.Status)
		summary.LatestWorkflow = &wf
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ProjectMemorySummary{}, err
	}

	nextAct, naErr := s.nextProjectAction(ctx, tx, projectID)
	if naErr != nil {
		return ProjectMemorySummary{}, naErr
	}
	if nextAct.Kind != "" {
		summary.NextAction = &nextAct
	}

	compRows, err := tx.QueryContext(ctx, `SELECT
		l.link_id, mv.path, l.manuscript_version_id,
		mv.version_id IS NOT (
			SELECT version_id FROM workspace_versions WHERE project_id = l.project_id AND path = mv.path ORDER BY ordinal DESC LIMIT 1
		),
		l.selected_text, l.task_id, l.metric, l.value,
		iv.path, iv.version_id, iv.sha256,
		iv.version_id IS NOT (
			SELECT version_id FROM workspace_versions WHERE project_id = l.project_id AND path = iv.path ORDER BY ordinal DESC LIMIT 1
		),
		EXISTS (
			SELECT 1 FROM manuscript_evidence_reviews rk
			WHERE rk.project_id = l.project_id
			  AND rk.source_link_id = l.link_id
			  AND rk.target_version_id = l.manuscript_version_id
			  AND rk.action = 'keep_original'
			  AND rk.observed_input_version_id = (
				SELECT version_id FROM workspace_versions WHERE project_id = l.project_id AND path = iv.path ORDER BY ordinal DESC LIMIT 1
			  )
		)
		FROM manuscript_comparison_links l
		JOIN workspace_versions mv ON mv.project_id = l.project_id AND mv.version_id = l.manuscript_version_id
		JOIN workspace_versions iv ON iv.project_id = l.project_id AND iv.version_id = l.input_version_id
		WHERE l.project_id = ?
		  AND NOT EXISTS (
			SELECT 1 FROM manuscript_evidence_reviews r
			WHERE r.project_id = l.project_id
			  AND r.source_link_id = l.link_id
			  AND r.action IN ('rebind', 'dismiss')
		  )
		ORDER BY l.ordinal DESC LIMIT 100`, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	keptHistoricalLinks := make(map[string]bool)
	for compRows.Next() {
		var item projectEvidenceChain
		var historicalSource bool
		item.Kind = "comparison"
		if err := compRows.Scan(
			&item.LinkID, &item.ManuscriptPath, &item.ManuscriptVersionID, &item.ManuscriptOutdated,
			&item.SelectedText, &item.TaskID, &item.Metric, &item.Value,
			&item.SourcePath, &item.SourceVersionID, &item.SourceSHA256, &item.SourceChanged,
			&historicalSource,
		); err != nil {
			compRows.Close()
			return ProjectMemorySummary{}, err
		}
		if historicalSource {
			keptHistoricalLinks[item.LinkID] = true
			item.SourceSummary = fmt.Sprintf("配对指标 %s = %s（来源：%s · 采用历史来源）", item.Metric, item.Value, item.SourcePath)
		} else {
			item.SourceSummary = fmt.Sprintf("配对指标 %s = %s（来源：%s）", item.Metric, item.Value, item.SourcePath)
		}
		summary.EvidenceChain = append(summary.EvidenceChain, item)
	}
	if err := compRows.Err(); err != nil {
		compRows.Close()
		return ProjectMemorySummary{}, err
	}
	compRows.Close()

	pdfRows, err := tx.QueryContext(ctx, `SELECT
		l.link_id, mv.path, l.manuscript_version_id,
		mv.version_id IS NOT (
			SELECT version_id FROM workspace_versions WHERE project_id = l.project_id AND path = mv.path ORDER BY ordinal DESC LIMIT 1
		),
		l.selected_text, l.material_id, m.name, m.sha256, l.page, l.quote,
		EXISTS (
			SELECT 1 FROM materials newer WHERE newer.project_id = m.project_id AND newer.name = m.name AND newer.ordinal > m.ordinal
		),
		COALESCE(c.doi, ''), c.metadata_json
		FROM manuscript_pdf_links l
		JOIN workspace_versions mv ON mv.project_id = l.project_id AND mv.version_id = l.manuscript_version_id
		JOIN materials m ON m.project_id = l.project_id AND m.material_id = l.material_id
		LEFT JOIN manuscript_pdf_citations binding ON binding.link_id = l.link_id AND binding.project_id = l.project_id
		LEFT JOIN literature_citations c ON c.project_id = binding.project_id AND c.doi = binding.doi
		WHERE l.project_id = ?
		ORDER BY l.ordinal DESC LIMIT 100`, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	for pdfRows.Next() {
		var item projectEvidenceChain
		var metadata []byte
		item.Kind = "pdf"
		if err := pdfRows.Scan(
			&item.LinkID, &item.ManuscriptPath, &item.ManuscriptVersionID, &item.ManuscriptOutdated,
			&item.SelectedText, &item.MaterialID, &item.MaterialName, &item.SourceSHA256, &item.Page, &item.Quote,
			&item.SourceChanged, &item.CitationDOI, &metadata,
		); err != nil {
			pdfRows.Close()
			return ProjectMemorySummary{}, err
		}
		if len(metadata) > 0 {
			var work literature.Work
			if json.Unmarshal(metadata, &work) == nil {
				item.CitationTitle = work.Title
			}
		}
		if item.CitationDOI != "" {
			item.SourceSummary = fmt.Sprintf("PDF 第 %d 页（%s） · DOI %s", item.Page, item.MaterialName, item.CitationDOI)
		} else {
			item.SourceSummary = fmt.Sprintf("PDF 第 %d 页（%s）", item.Page, item.MaterialName)
		}
		summary.EvidenceChain = append(summary.EvidenceChain, item)
	}
	if err := pdfRows.Err(); err != nil {
		pdfRows.Close()
		return ProjectMemorySummary{}, err
	}
	pdfRows.Close()

	for _, item := range summary.EvidenceChain {
		if item.SourceChanged && !keptHistoricalLinks[item.LinkID] {
			claim := projectAffectedClaim{
				Kind:                item.Kind,
				LinkID:              item.LinkID,
				ManuscriptPath:      item.ManuscriptPath,
				ManuscriptVersionID: item.ManuscriptVersionID,
				SelectedText:        item.SelectedText,
				SourceSummary:       item.SourceSummary,
			}
			if item.Kind == "comparison" {
				claim.ImpactReason = fmt.Sprintf("关联数据文件 %s 已换版，原指标 %s = %s 需按新版数据复核", item.SourcePath, item.Metric, item.Value)
				claim.SuggestedAction = "建议重新运行配对计算并更新此论点绑定的指标与数据版本"
			} else {
				claim.ImpactReason = fmt.Sprintf("关联资料 %s 已有同名新版，原第 %d 页引用需复核", item.MaterialName, item.Page)
				claim.SuggestedAction = "建议核对新版 PDF 对应页码与引文并更新证据绑定"
			}
			summary.AffectedClaims = append(summary.AffectedClaims, claim)
		}
	}

	currentLinkedVersionIDs := make(map[string]bool)
	linkedRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT manuscript_version_id FROM manuscript_comparison_links WHERE project_id = ?
		UNION
		SELECT DISTINCT manuscript_version_id FROM manuscript_pdf_links WHERE project_id = ?
	`, projectID, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	for linkedRows.Next() {
		var versionID string
		if err := linkedRows.Scan(&versionID); err != nil {
			linkedRows.Close()
			return ProjectMemorySummary{}, err
		}
		if versionID != "" {
			currentLinkedVersionIDs[versionID] = true
		}
	}
	if err := linkedRows.Err(); err != nil {
		linkedRows.Close()
		return ProjectMemorySummary{}, err
	}
	linkedRows.Close()

	verifiedTokens := make([]string, 0)
	citRows, err := tx.QueryContext(ctx, `SELECT doi FROM literature_citations WHERE project_id = ?`, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	for citRows.Next() {
		var doi string
		if err := citRows.Scan(&doi); err != nil {
			citRows.Close()
			return ProjectMemorySummary{}, err
		}
		if doi != "" {
			verifiedTokens = append(verifiedTokens, strings.ToLower(doi))
			if key := strings.ToLower(citationKey(doi)); key != "" {
				verifiedTokens = append(verifiedTokens, key)
			}
		}
	}
	if err := citRows.Err(); err != nil {
		citRows.Close()
		return ProjectMemorySummary{}, err
	}
	citRows.Close()

	mdRows, err := tx.QueryContext(ctx, `SELECT `+workspaceFileColumns+` FROM workspace_versions
		WHERE project_id = ? AND ordinal IN (
			SELECT MAX(ordinal) FROM workspace_versions
			WHERE project_id = ? AND (LOWER(path) LIKE '%.md' OR LOWER(path) LIKE '%.markdown')
			GROUP BY path
		)
		ORDER BY ordinal DESC LIMIT 100`, projectID, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	var mdFiles []WorkspaceFile
	for mdRows.Next() {
		file, err := scanWorkspaceFile(mdRows)
		if err != nil {
			mdRows.Close()
			return ProjectMemorySummary{}, err
		}
		mdFiles = append(mdFiles, file)
	}
	if err := mdRows.Err(); err != nil {
		mdRows.Close()
		return ProjectMemorySummary{}, err
	}
	mdRows.Close()

	for _, file := range mdFiles {
		if currentLinkedVersionIDs[file.VersionID] {
			continue
		}
		hasVerifiedRef := false
		if len(verifiedTokens) > 0 {
			if doc, readErr := s.readWorkspaceDocument(file); readErr == nil {
				lowerContent := strings.ToLower(doc.Content)
				for _, token := range verifiedTokens {
					if strings.Contains(lowerContent, token) {
						hasVerifiedRef = true
						break
					}
				}
			}
		}
		if !hasVerifiedRef {
			summary.MissingEvidenceFiles = append(summary.MissingEvidenceFiles, projectMissingEvidenceFile{
				Path:      file.Path,
				VersionID: file.VersionID,
				SHA256:    file.SHA256,
				Size:      file.Size,
				UpdatedAt: file.CreatedAt,
				Reason:    "尚未关联配对指标数据、PDF 选文或已核验文献来源，存在缺证据风险",
			})
		}
	}

	expLogs, err := listProjectExperimentLogs(ctx, tx, projectID)
	if err != nil {
		return ProjectMemorySummary{}, err
	}
	summary.ExperimentLogs = expLogs

	return summary, nil
}

func listProjectExperimentLogs(ctx context.Context, tx *sql.Tx, projectID string) ([]projectExperimentLog, error) {
	logs := make([]projectExperimentLog, 0)

	compRows, err := tx.QueryContext(ctx, `SELECT task_id, instruction, status, inputs_json, result_json, message, created_at
		FROM tasks
		WHERE project_id = ? AND kind = ? AND status IN ('SUCCEEDED', 'FAILED') AND `+standaloneTask+`
		ORDER BY ordinal DESC LIMIT ?`, projectID, experimentComparisonTask, projectMemoryMaxExpLogs)
	if err != nil {
		return nil, err
	}
	for compRows.Next() {
		var taskID, instruction, status, inputsJSON, resultJSON, message, createdAt string
		if err := compRows.Scan(&taskID, &instruction, &status, &inputsJSON, &resultJSON, &message, &createdAt); err != nil {
			compRows.Close()
			return nil, err
		}
		entry := projectExperimentLog{
			Kind:      "comparison",
			ID:        taskID,
			Title:     instruction,
			Status:    status,
			CreatedAt: createdAt,
		}
		var inputs []taskInput
		if json.Unmarshal([]byte(inputsJSON), &inputs) == nil && len(inputs) > 0 {
			entry.InputPath = inputs[0].Path
			entry.InputSHA256 = inputs[0].SHA256
		}
		if status == taskSucceeded && resultJSON != "" {
			var report experimentComparisonReport
			if json.Unmarshal([]byte(resultJSON), &report) == nil {
				if entry.InputPath == "" {
					entry.InputPath = report.Input.Path
				}
				if entry.InputSHA256 == "" {
					entry.InputSHA256 = report.Input.SHA256
				}
				entry.Metric = fmt.Sprintf("基线均值 %s / 方案均值 %s / 平均差 %s（有效 %d 行）",
					report.Metrics.BaselineMean, report.Metrics.VariantMean, report.Metrics.MeanDifference, report.Metrics.PairedRows)
			}
		}
		if entry.Metric == "" {
			if message != "" {
				entry.Metric = message
			} else if status == taskSucceeded {
				entry.Metric = "配对计算完成"
			} else {
				entry.Metric = "计算失败"
			}
		}
		logs = append(logs, entry)
	}
	if err := compRows.Err(); err != nil {
		compRows.Close()
		return nil, err
	}
	compRows.Close()

	scriptRows, err := tx.QueryContext(ctx, `SELECT run_id, script_path, script_sha256, input_path, input_sha256, status, exit_code, error_message, created_at, finished_at
		FROM script_runs
		WHERE project_id = ? AND status IN ('SUCCEEDED', 'FAILED', 'TIMED_OUT')
		ORDER BY ordinal DESC LIMIT ?`, projectID, projectMemoryMaxExpLogs)
	if err != nil {
		return nil, err
	}
	for scriptRows.Next() {
		var runID, scriptPath, scriptSHA, inputPath, inputSHA, status, errMsg, createdAt, finishedAt string
		var exitCode sql.NullInt64
		if err := scriptRows.Scan(&runID, &scriptPath, &scriptSHA, &inputPath, &inputSHA, &status, &exitCode, &errMsg, &createdAt, &finishedAt); err != nil {
			scriptRows.Close()
			return nil, err
		}
		entry := projectExperimentLog{
			Kind:        "script",
			ID:          runID,
			Title:       scriptPath,
			Status:      status,
			InputPath:   inputPath,
			InputSHA256: inputSHA,
			CreatedAt:   createdAt,
			FinishedAt:  finishedAt,
		}
		if entry.InputPath == "" {
			entry.InputPath = scriptPath
		}
		if entry.InputSHA256 == "" {
			entry.InputSHA256 = scriptSHA
		}
		if exitCode.Valid {
			code := int(exitCode.Int64)
			entry.ExitCode = &code
			entry.Metric = fmt.Sprintf("退出码 %d", code)
			if errMsg != "" {
				entry.Metric += " · " + errMsg
			}
		} else if errMsg != "" {
			entry.Metric = errMsg
		} else if status == scriptStatusTimedOut {
			entry.Metric = "执行超时"
		} else {
			entry.Metric = status
		}
		logs = append(logs, entry)
	}
	if err := scriptRows.Err(); err != nil {
		scriptRows.Close()
		return nil, err
	}
	scriptRows.Close()

	logTime := func(item projectExperimentLog) string {
		if item.FinishedAt != "" {
			return item.FinishedAt
		}
		return item.CreatedAt
	}
	slices.SortFunc(logs, func(a, b projectExperimentLog) int {
		if cmp := strings.Compare(logTime(b), logTime(a)); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(b.CreatedAt, a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.ID, a.ID)
	})
	if len(logs) > projectMemoryMaxExpLogs {
		logs = logs[:projectMemoryMaxExpLogs]
	}
	return logs, nil
}

func (s *Store) handleProjectMemorySummary(w http.ResponseWriter, r *http.Request) {
	summary, err := s.projectMemorySummary(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
	case err != nil:
		writeStoreError(w, "project memory summary", err)
	default:
		writeJSON(w, http.StatusOK, summary)
	}
}

func isMarkdownWorkspacePath(filePath string) bool {
	lower := strings.ToLower(strings.TrimSpace(filePath))
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}

func isUserEditableResumePath(filePath string) bool {
	p := strings.TrimSpace(filePath)
	if p == "" || p == manuscriptBlackboardPath || strings.HasPrefix(p, ".provena/") {
		return false
	}
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") || strings.HasSuffix(lower, ".csv") || strings.HasSuffix(lower, ".html")
}

func (s *Store) nextProjectAction(ctx context.Context, tx *sql.Tx, projectID string) (projectNextAction, error) {
	project, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE project_id = ?`, projectID))
	if err != nil {
		return projectNextAction{}, err
	}
	if project.Status == projectArchived {
		return projectNextAction{}, nil
	}

	// Priority 1: Workflow awaiting human decision, attention, or active step progress.
	var wfRunID, wfStatus string
	err = tx.QueryRowContext(ctx, `SELECT run_id, status FROM workflow_runs WHERE project_id = ? ORDER BY ordinal DESC LIMIT 1`, projectID).
		Scan(&wfRunID, &wfStatus)
	if err == nil {
		wfStatus = workflowRunStatus(wfStatus)
		switch wfStatus {
		case workflowWaiting, workflowWaitingTopic, workflowPaused, workflowRangeCompleted, taskFailed, taskInterrupted, taskQueued, taskRunning, workflowPausing:
			reason := "工作流有待确认的检查点或暂停步骤，请审阅后决定下一步。"
			switch wfStatus {
			case workflowWaitingTopic:
				reason = "工作流已生成入围候选题目，等待你选定研究题目。"
			case workflowPaused:
				reason = "工作流已暂停，请核对当前步骤诊断或授权范围后决定是否继续。"
			case taskFailed, taskInterrupted:
				reason = "工作流有未完成或中断的步骤，请查看诊断并决定重试或调整。"
			case taskQueued, taskRunning, workflowPausing:
				reason = "工作流正在执行中，可前往查看实时步骤进度。"
			}
			return projectNextAction{
				Kind:   "workflow",
				RunID:  wfRunID,
				Reason: reason,
			}, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return projectNextAction{}, err
	}

	// Priority 2: Latest Markdown manuscript with unhandled evidence review (mismatch, source change, or pending historical link),
	// ordered by latest primary manuscript first (paper/* preferred when present, ordered by ordinal DESC), then earliest unhandled item.
	latestFiles, err := listWorkspaceFilesInTx(ctx, tx, projectID, 40)
	if err != nil {
		return projectNextAction{}, err
	}
	var mdFiles []WorkspaceFile
	for _, f := range latestFiles {
		if isMarkdownWorkspacePath(f.Path) && f.Path != lessonsLearnedPath {
			mdFiles = append(mdFiles, f)
		}
	}
	slices.SortStableFunc(mdFiles, func(a, b WorkspaceFile) int {
		aPrimary := strings.HasPrefix(a.Path, "paper/")
		bPrimary := strings.HasPrefix(b.Path, "paper/")
		if aPrimary != bPrimary {
			if aPrimary {
				return -1
			}
			return 1
		}
		if a.ordinal > b.ordinal {
			return -1
		}
		if a.ordinal < b.ordinal {
			return 1
		}
		return 0
	})

	for _, file := range mdFiles {
		doc, rErr := s.readWorkspaceDocument(file)
		if rErr != nil {
			continue
		}
		links, lErr := listManuscriptComparisonLinksTx(ctx, tx, projectID, file.VersionID)
		if lErr != nil {
			return projectNextAction{}, lErr
		}
		// Load all pending evidence review items for this manuscript (unpaginated cursor=0, up to 200 items so earliest ordinal is found).
		evReview, eErr := s.evidenceReviewFromLoadedTx(ctx, tx, projectID, file, doc.Content, links, 0)
		if eErr != nil {
			return projectNextAction{}, eErr
		}

		type candidateEvidence struct {
			ordinal      int64
			sourceLinkID string
			line         int
			reason       string
		}
		var best *candidateEvidence
		consider := func(c candidateEvidence) {
			if best == nil || c.ordinal < best.ordinal {
				cp := c
				best = &cp
			}
		}

		// Active same-version numerical mismatches (links are ordered by l.ordinal ASC).
		for idx, link := range links {
			eval := evaluateComparisonLink(doc.Content, link)
			if eval.HasNumbers && !eval.Matched {
				var linkOrd int64 = int64(idx + 1)
				_ = tx.QueryRowContext(ctx, `SELECT ordinal FROM manuscript_comparison_links WHERE project_id = ? AND link_id = ?`, projectID, link.LinkID).Scan(&linkOrd)
				consider(candidateEvidence{
					ordinal:      linkOrd,
					sourceLinkID: link.LinkID,
					line:         eval.Line,
					reason:       fmt.Sprintf("稿件 %s 第 %d 行数字与已绑定的配对计算指标（%s = %s）不一致，请复核。", file.Path, eval.Line, link.Metric, link.Value),
				})
			}
		}

		// Pending historical / source-changed items (may exceed 25 if many; walk pages if NextBefore is present to guarantee earliest unhandled item).
		curReview := evReview
		for {
			for _, item := range curReview.Items {
				line := 0
				if item.Match == "unique" && item.Line > 0 {
					line = item.Line
				}
				reason := fmt.Sprintf("稿件 %s 存在待复核的历史证据绑定，请确认重新绑定或解除。", file.Path)
				if item.SourceChanged {
					reason = fmt.Sprintf("稿件 %s 引用的数据表 %s 已换版，请对比新旧计算结果并确认口径。", file.Path, item.InputPath)
				}
				consider(candidateEvidence{
					ordinal:      item.SourceOrdinal,
					sourceLinkID: item.SourceLinkID,
					line:         line,
					reason:       reason,
				})
			}
			if curReview.NextBefore == "" {
				break
			}
			beforeOrd, pErr := strconv.ParseInt(curReview.NextBefore, 10, 64)
			if pErr != nil || beforeOrd <= 0 {
				break
			}
			nextPage, nErr := s.evidenceReviewFromLoadedTx(ctx, tx, projectID, file, doc.Content, links, beforeOrd)
			if nErr != nil || len(nextPage.Items) == 0 {
				break
			}
			curReview = nextPage
		}

		if best != nil {
			return projectNextAction{
				Kind:         "reviewEvidence",
				VersionID:    file.VersionID,
				Path:         file.Path,
				SourceLinkID: best.sourceLinkID,
				Line:         best.line,
				Reason:       best.reason,
			}, nil
		}

		// Also check PDF evidence links on this current manuscript version whose source PDF material changed.
		var pdfLinkID, pdfMatName string
		pdfErr := tx.QueryRowContext(ctx, `
			SELECT l.link_id, m.name
			FROM manuscript_pdf_links l
			JOIN materials m ON m.project_id = l.project_id AND m.material_id = l.material_id
			WHERE l.project_id = ? AND l.manuscript_version_id = ?
			  AND EXISTS (
				SELECT 1 FROM materials m2
				WHERE m2.project_id = l.project_id AND m2.name = m.name AND m2.ordinal > m.ordinal AND m2.sha256 <> l.material_sha256
			  )
			ORDER BY l.ordinal ASC LIMIT 1
		`, projectID, file.VersionID).Scan(&pdfLinkID, &pdfMatName)
		if pdfErr == nil && pdfLinkID != "" {
			return projectNextAction{
				Kind:         "reviewEvidence",
				VersionID:    file.VersionID,
				Path:         file.Path,
				SourceLinkID: pdfLinkID,
				Reason:       fmt.Sprintf("稿件 %s 引用的 PDF 资料 %s 已上传新版本，请核对页码与引文节选。", file.Path, pdfMatName),
			}, nil
		}
	}

	// Priority 3: Resume editing the most recently saved user file.
	for _, f := range latestFiles {
		if isUserEditableResumePath(f.Path) {
			return projectNextAction{
				Kind:      "resumeFile",
				VersionID: f.VersionID,
				Path:      f.Path,
				Reason:    fmt.Sprintf("继续编辑最近保存的工作区文件 %s。", f.Path),
			}, nil
		}
	}

	// Priority 4: Empty project -> recommend template-appropriate local-first start action.
	startReason := "在文本工作区导入或新建初稿，开始本地编辑与检查。"
	switch project.TemplateID {
	case "experiment":
		startReason = "在工作区导入含 baseline / variant 的 CSV 数据表，运行本机配对统计。"
	case "market_research":
		startReason = "上传问卷调查数据表（CSV/TSV），直接进入问卷清洗与统计分析。"
	case "interactive_survey":
		startReason = "创建本机互动问卷题目或上传已有调查数据表。"
	case "literature_review":
		startReason = "前往资料与文献库通过 DOI 或 Crossref 登记参考文献。"
	case "topic", "proposal":
		startReason = "新建研究简报（research/brief.md）记录研究问题与边界。"
	}
	return projectNextAction{
		Kind:   "start",
		Reason: startReason,
	}, nil
}
