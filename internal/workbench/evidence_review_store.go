package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const evidenceReviewsSchema = `
	CREATE TABLE IF NOT EXISTS manuscript_evidence_reviews (
		ordinal INTEGER PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(project_id),
		request_id TEXT NOT NULL,
		request_hash TEXT NOT NULL,
		source_link_id TEXT NOT NULL REFERENCES manuscript_comparison_links(link_id),
		target_version_id TEXT NOT NULL REFERENCES workspace_versions(version_id),
		observed_input_version_id TEXT NOT NULL REFERENCES workspace_versions(version_id),
		action TEXT NOT NULL CHECK (action IN ('rebind', 'dismiss', 'keep_original')),
		result_link_id TEXT REFERENCES manuscript_comparison_links(link_id),
		reason TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		UNIQUE (project_id, request_id),
		UNIQUE (project_id, source_link_id, target_version_id, observed_input_version_id)
	);
	CREATE INDEX IF NOT EXISTS manuscript_evidence_reviews_target ON manuscript_evidence_reviews(project_id, target_version_id);
	CREATE INDEX IF NOT EXISTS manuscript_evidence_reviews_source ON manuscript_evidence_reviews(project_id, source_link_id);
	PRAGMA user_version = 74;
`

func migrateEvidenceReviews(tx *sql.Tx) error {
	_, err := tx.Exec(evidenceReviewsSchema)
	return err
}

var (
	errEvidenceRequestConflict  = errors.New("evidence review request ID already used with different parameters")
	errEvidenceDecisionConflict = errors.New("evidence review decision conflicts with existing decision")
	errEvidenceInputConflict    = errors.New("observed input CSV version is outdated")
	errEvidenceInvalidDecision  = errors.New("invalid evidence review decision parameters")
	errEvidenceInvalidReason    = errors.New("evidence review reason is required")
)

type evidenceReviewInput struct {
	RequestID              string `json:"requestId"`
	SourceLinkID           string `json:"sourceLinkId"`
	ObservedInputVersionID string `json:"observedInputVersionId"`
	Action                 string `json:"action"`
	Reason                 string `json:"reason,omitempty"`
	TaskID                 string `json:"taskId,omitempty"`
	Metric                 string `json:"metric,omitempty"`
	StartByte              *int   `json:"startByte,omitempty"`
	EndByte                *int   `json:"endByte,omitempty"`
}

type evidenceReviewReceipt struct {
	RequestID              string                  `json:"requestId"`
	Action                 string                  `json:"action"`
	TargetVersionID        string                  `json:"targetVersionId"`
	SourceLinkID           string                  `json:"sourceLinkId"`
	ResultLinkID           string                  `json:"resultLinkId,omitempty"`
	ObservedInputVersionID string                  `json:"observedInputVersionId"`
	Link                   *manuscriptEvidenceLink `json:"link,omitempty"`
}

func computeEvidenceReviewHash(targetVersionID string, in evidenceReviewInput, reason string) string {
	type canonical struct {
		TargetVersionID        string `json:"targetVersionId"`
		SourceLinkID           string `json:"sourceLinkId"`
		ObservedInputVersionID string `json:"observedInputVersionId"`
		Action                 string `json:"action"`
		Reason                 string `json:"reason,omitempty"`
		TaskID                 string `json:"taskId,omitempty"`
		Metric                 string `json:"metric,omitempty"`
		StartByte              *int   `json:"startByte,omitempty"`
		EndByte                *int   `json:"endByte,omitempty"`
	}
	raw, _ := json.Marshal(canonical{
		TargetVersionID:        targetVersionID,
		SourceLinkID:           in.SourceLinkID,
		ObservedInputVersionID: in.ObservedInputVersionID,
		Action:                 in.Action,
		Reason:                 reason,
		TaskID:                 in.TaskID,
		Metric:                 in.Metric,
		StartByte:              in.StartByte,
		EndByte:                in.EndByte,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Store) applyEvidenceReview(ctx context.Context, projectID, versionID string, input evidenceReviewInput) (evidenceReviewReceipt, bool, error) {
	var empty evidenceReviewReceipt
	trimmedReason := strings.TrimSpace(input.Reason)
	switch input.Action {
	case "rebind":
		if !validRequestID(input.TaskID) || (input.Metric != "baselineMean" && input.Metric != "variantMean" && input.Metric != "meanDifference") {
			return empty, false, errEvidenceInvalidDecision
		}
		if input.StartByte == nil || input.EndByte == nil || *input.StartByte < 0 || *input.EndByte <= *input.StartByte {
			return empty, false, errInvalidManuscriptSelection
		}
	case "dismiss", "keep_original":
		if trimmedReason == "" || len(trimmedReason) > 2048 || !utf8.ValidString(trimmedReason) || strings.ContainsRune(trimmedReason, 0) {
			return empty, false, errEvidenceInvalidReason
		}
		if input.TaskID != "" || input.Metric != "" || input.StartByte != nil || input.EndByte != nil {
			return empty, false, errEvidenceInvalidDecision
		}
	default:
		return empty, false, errEvidenceInvalidDecision
	}

	reqHash := computeEvidenceReviewHash(versionID, input, trimmedReason)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, false, err
	}
	defer tx.Rollback()

	var projectExists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE project_id = ?`, projectID).Scan(&projectExists); err != nil {
		return empty, false, err
	}

	// 1. Check idempotent replay first.
	var (
		existingHash, existingSrcLink, existingTargetVer, existingObsVer, existingAction, existingResLink string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT request_hash, source_link_id, target_version_id, observed_input_version_id, action, COALESCE(result_link_id, '')
		FROM manuscript_evidence_reviews
		WHERE project_id = ? AND request_id = ?`,
		projectID, input.RequestID,
	).Scan(&existingHash, &existingSrcLink, &existingTargetVer, &existingObsVer, &existingAction, &existingResLink)
	if err == nil {
		if existingHash != reqHash {
			return empty, false, errEvidenceRequestConflict
		}
		receipt := evidenceReviewReceipt{
			RequestID:              input.RequestID,
			Action:                 existingAction,
			TargetVersionID:        existingTargetVer,
			SourceLinkID:           existingSrcLink,
			ResultLinkID:           existingResLink,
			ObservedInputVersionID: existingObsVer,
		}
		if existingResLink != "" {
			if link, lErr := scanManuscriptEvidence(tx.QueryRowContext(ctx, selectManuscriptEvidence+` AND l.link_id = ?`, projectID, existingTargetVer, existingResLink)); lErr == nil {
				receipt.Link = &link
			}
		}
		return receipt, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, false, err
	}

	// 2. Verify target manuscript version belongs to project, is Markdown, and is the latest saved version of its path.
	targetFile, err := lookupWorkspaceVersion(ctx, tx, projectID, versionID)
	if err != nil {
		return empty, false, err
	}
	if !markdownPath(targetFile.Path) {
		return empty, false, errInvalidManuscriptSelection
	}
	latestManuscript, err := currentWorkspaceFile(ctx, tx, projectID, targetFile.Path)
	if err != nil {
		return empty, false, err
	}
	if latestManuscript.VersionID != versionID {
		return empty, false, errWorkspaceConflict
	}

	// 3. Verify sourceLink belongs to the same project and manuscript path on an earlier version.
	var (
		srcVerID, srcPath string
		srcOrdinal        int64
		inputCSVPath      string
		srcInputVerID     string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT l.manuscript_version_id, mw.path, mw.ordinal, iv.path, l.input_version_id
		FROM manuscript_comparison_links l
		JOIN workspace_versions mw ON mw.project_id = l.project_id AND mw.version_id = l.manuscript_version_id
		JOIN workspace_versions iv ON iv.project_id = l.project_id AND iv.version_id = l.input_version_id
		WHERE l.project_id = ? AND l.link_id = ?`,
		projectID, input.SourceLinkID,
	).Scan(&srcVerID, &srcPath, &srcOrdinal, &inputCSVPath, &srcInputVerID)
	if err != nil {
		return empty, false, err
	}
	if srcPath != targetFile.Path {
		return empty, false, errEvidenceInvalidDecision
	}
	if srcOrdinal > targetFile.ordinal {
		return empty, false, errWorkspaceConflict
	}

	// 4. Verify observed CSV version matches the latest version of that CSV path.
	latestCSV, err := currentWorkspaceFile(ctx, tx, projectID, inputCSVPath)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return empty, false, errEvidenceInputConflict
		}
		return empty, false, err
	}
	if latestCSV.VersionID != input.ObservedInputVersionID {
		return empty, false, errEvidenceInputConflict
	}
	if srcVerID == versionID {
		// Same-manuscript-version decisions apply when the pinned CSV source has changed.
		if latestCSV.VersionID == srcInputVerID {
			return empty, false, errEvidenceInvalidDecision
		}
	} else if input.Action == "keep_original" {
		// Prior-version links must first be rebound or dismissed onto the current manuscript version.
		return empty, false, errEvidenceInvalidDecision
	}

	// 5. Reject if sourceLink was already replaced or dismissed up to targetFile.ordinal, or concurrent decision exists.
	var alreadyResolved int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM manuscript_evidence_reviews r
		JOIN workspace_versions tv ON tv.project_id = r.project_id AND tv.version_id = r.target_version_id
		WHERE r.project_id = ? AND r.source_link_id = ?
		  AND tv.path = ? AND tv.ordinal <= ?
		  AND r.action IN ('rebind', 'dismiss')`,
		projectID, input.SourceLinkID, targetFile.Path, targetFile.ordinal,
	).Scan(&alreadyResolved); err != nil {
		return empty, false, err
	}
	if alreadyResolved > 0 {
		return empty, false, errEvidenceDecisionConflict
	}

	var businessDup int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM manuscript_evidence_reviews
		WHERE project_id = ? AND source_link_id = ? AND target_version_id = ? AND observed_input_version_id = ?`,
		projectID, input.SourceLinkID, versionID, input.ObservedInputVersionID,
	).Scan(&businessDup); err != nil {
		return empty, false, err
	}
	if businessDup > 0 {
		return empty, false, errEvidenceDecisionConflict
	}

	// 6. Execute action inside the same transaction.
	var (
		resultLinkID  string
		resultLinkPtr *manuscriptEvidenceLink
	)
	if input.Action == "rebind" {
		report, rErr := readExperimentReport(ctx, tx, projectID, input.TaskID)
		if rErr != nil {
			return empty, false, rErr
		}
		if report.Input.Path != inputCSVPath {
			return empty, false, errEvidenceInvalidDecision
		}
		if srcVerID == versionID && report.Input.VersionID != latestCSV.VersionID {
			return empty, false, errEvidenceInvalidDecision
		}
		replacingID := ""
		if srcVerID == versionID {
			replacingID = input.SourceLinkID
		}
		link, _, iErr := s.insertManuscriptEvidenceTx(ctx, tx, projectID, versionID, manuscriptEvidenceInput{
			TaskID: input.TaskID,
			Metric: input.Metric,
			Start:  *input.StartByte,
			End:    *input.EndByte,
		}, replacingID)
		if iErr != nil {
			return empty, false, iErr
		}
		if link.LinkID == input.SourceLinkID {
			return empty, false, errEvidenceInvalidDecision
		}
		resultLinkID = link.LinkID
		resultLinkPtr = &link
	}

	var nullResult sql.NullString
	if resultLinkID != "" {
		nullResult = sql.NullString{String: resultLinkID, Valid: true}
	}
	now := time.Now().UTC().Format(createdAtLayout)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO manuscript_evidence_reviews
		(project_id, request_id, request_hash, source_link_id, target_version_id, observed_input_version_id, action, result_link_id, reason, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID, input.RequestID, reqHash, input.SourceLinkID, versionID, input.ObservedInputVersionID,
		input.Action, nullResult, trimmedReason, now,
	); err != nil {
		return empty, false, err
	}

	eventPayload := map[string]any{
		"action":                 input.Action,
		"targetVersionId":        versionID,
		"sourceLinkId":           input.SourceLinkID,
		"observedInputVersionId": input.ObservedInputVersionID,
	}
	if resultLinkID != "" {
		eventPayload["resultLinkId"] = resultLinkID
	}
	if err := appendProjectEvent(ctx, tx, projectID, projectEventEvidenceReviewed, versionID,
		fmt.Sprintf("已记录证据复核决定（%s）", input.Action), eventPayload); err != nil {
		return empty, false, err
	}

	if err := tx.Commit(); err != nil {
		return empty, false, err
	}
	return evidenceReviewReceipt{
		RequestID:              input.RequestID,
		Action:                 input.Action,
		TargetVersionID:        versionID,
		SourceLinkID:           input.SourceLinkID,
		ResultLinkID:           resultLinkID,
		ObservedInputVersionID: input.ObservedInputVersionID,
		Link:                   resultLinkPtr,
	}, true, nil
}

func (s *Store) handleListEvidenceReviews(w http.ResponseWriter, r *http.Request) {
	before, err := eventCursor(r.URL.Query().Get("before"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_CURSOR", "证据复核游标无效。")
		return
	}
	summary, err := s.evidenceReview(r.Context(), r.PathValue("id"), r.PathValue("versionId"), before)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该 Markdown 稿件版本。")
	case err != nil:
		writeStoreError(w, "list manuscript evidence reviews", err)
	default:
		writeJSON(w, http.StatusOK, summary)
	}
}

func (s *Store) handleApplyEvidenceReview(w http.ResponseWriter, r *http.Request) {
	var input evidenceReviewInput
	if !readJSON(w, r, &input, 8<<10) {
		return
	}
	if !validRequestID(input.RequestID) || !validRequestID(input.SourceLinkID) || !validRequestID(input.ObservedInputVersionID) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提供有效的请求标识、历史关联标识与当前数据版本标识。")
		return
	}
	if input.Action != "rebind" && input.Action != "dismiss" && input.Action != "keep_original" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "证据复核动作无效。")
		return
	}
	receipt, created, err := s.applyEvidenceReview(r.Context(), r.PathValue("id"), r.PathValue("versionId"), input)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到对应的项目、稿件版本或历史证据关联。")
	case errors.Is(err, errEvidenceRequestConflict):
		writeError(w, http.StatusConflict, "REQUEST_CONFLICT", "同一请求标识已被用于不同的证据复核参数。")
	case errors.Is(err, errWorkspaceConflict):
		writeError(w, http.StatusConflict, "MANUSCRIPT_VERSION_CHANGED", "稿件已有新版本，当前标签页已过期；请刷新后在最新保存版确认。")
	case errors.Is(err, errEvidenceInputConflict):
		writeError(w, http.StatusConflict, "INPUT_VERSION_CHANGED", "配对数据 CSV 已更新，请刷新最新数据版本后再确认。")
	case errors.Is(err, errEvidenceDecisionConflict):
		writeError(w, http.StatusConflict, "DECISION_CONFLICT", "该证据关联已存在复核决定，请刷新最新状态。")
	case errors.Is(err, errManuscriptEvidenceLimit):
		writeError(w, http.StatusConflict, "EVIDENCE_LIMIT", "此稿件版本已关联 100 条有效配对计算证据。")
	case errors.Is(err, errInvalidManuscriptSelection):
		writeError(w, http.StatusUnprocessableEntity, "INVALID_SELECTION", "请从已保存的 Markdown 稿件中选取不超过 8 KiB 的完整文字。")
	case errors.Is(err, errEvidenceInvalidReason):
		writeError(w, http.StatusUnprocessableEntity, "INVALID_REASON", "排除或保留旧口径时必须填写不超过 2 KiB 的说明理由。")
	case errors.Is(err, errEvidenceInvalidDecision):
		writeError(w, http.StatusUnprocessableEntity, "INVALID_DECISION", "证据复核参数与目标数据路径或指标不匹配。")
	case err != nil:
		writeExperimentEvidenceError(w, err)
	case created:
		writeJSON(w, http.StatusCreated, receipt)
	default:
		writeJSON(w, http.StatusOK, receipt)
	}
}
