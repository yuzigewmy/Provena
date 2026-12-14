package workbench

import (
	"context"
	"database/sql"
	"math/big"
	"strconv"
	"strings"
)

const evidenceReviewPageSize = 25

type evidenceReviewItem struct {
	SourceLinkID          string `json:"sourceLinkId"`
	SourceOrdinal         int64  `json:"-"`
	SourceVersionID       string `json:"sourceVersionId"`
	SourcePath            string `json:"sourcePath"`
	InputPath             string `json:"inputPath,omitempty"`
	InputVersionID        string `json:"inputVersionId"`
	LatestInputVersionID  string `json:"latestInputVersionId,omitempty"`
	TaskID                string `json:"taskId"`
	Metric                string `json:"metric"`
	Value                 string `json:"value"`
	Text                  string `json:"text"`
	ContextExcerpt        string `json:"contextExcerpt,omitempty"`
	Match                 string `json:"match"`
	SourceChanged         bool   `json:"sourceChanged"`
	SameManuscriptVersion bool   `json:"sameManuscriptVersion,omitempty"`
	StartByte             *int   `json:"startByte,omitempty"`
	EndByte               *int   `json:"endByte,omitempty"`
	Line                  int    `json:"line,omitempty"`
}

type evidenceReviewSummary struct {
	Linked              int                  `json:"linked"`
	Compared            int                  `json:"compared"`
	Mismatched          int                  `json:"mismatched"`
	PendingCount        int                  `json:"pendingCount"`
	SourceChangedCount  int                  `json:"sourceChangedCount"`
	RecentLinkedVersion string               `json:"recentLinkedVersionId,omitempty"`
	NextBefore          string               `json:"nextBefore,omitempty"`
	Items               []evidenceReviewItem `json:"items"`
}

type comparisonLinkEval struct {
	Line                    int
	Tokens                  []string
	HasNumbers              bool
	Matched                 bool
	MultipleDistinctNumbers bool
}

func parseEvidenceTokenRat(token string) (*big.Rat, bool) {
	isPercent := strings.HasSuffix(token, "%")
	raw := strings.TrimSuffix(token, "%")
	if len(raw) == 0 || len(raw) > maxEvidenceNumberTokenLen {
		return nil, false
	}
	mantissa := raw
	if idx := strings.IndexAny(mantissa, "eE"); idx >= 0 {
		exp, err := strconv.Atoi(mantissa[idx+1:])
		if err != nil || exp < -maxEvidenceExponentAbs || exp > maxEvidenceExponentAbs {
			return nil, false
		}
		mantissa = mantissa[:idx]
	}
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		if len(mantissa)-dot-1 > maxEvidenceDecimalPlaces {
			return nil, false
		}
	}
	r, ok := new(big.Rat).SetString(raw)
	if !ok {
		return nil, false
	}
	if isPercent {
		r.Quo(r, big.NewRat(100, 1))
	}
	return r, true
}

func hasMultipleDistinctEvidenceNumbers(tokens []string) bool {
	if len(tokens) < 2 {
		return false
	}
	var seenRats []*big.Rat
	var seenRaw []string
	for _, tok := range tokens {
		if r, ok := parseEvidenceTokenRat(tok); ok {
			dup := false
			for _, prev := range seenRats {
				if r.Cmp(prev) == 0 {
					dup = true
					break
				}
			}
			if !dup {
				seenRats = append(seenRats, r)
			}
		} else {
			dup := false
			for _, prev := range seenRaw {
				if prev == tok {
					dup = true
					break
				}
			}
			if !dup {
				seenRaw = append(seenRaw, tok)
			}
		}
		if len(seenRats)+len(seenRaw) > 1 {
			return true
		}
	}
	return false
}

func evaluateComparisonLink(source string, link manuscriptEvidenceLink) comparisonLinkEval {
	eval := comparisonLinkEval{
		Line:   evidenceLinkLine(source, link.Start),
		Tokens: evidenceNumberPattern.FindAllString(link.Text, -1),
	}
	if len(eval.Tokens) == 0 {
		return eval
	}
	eval.HasNumbers = true
	eval.MultipleDistinctNumbers = hasMultipleDistinctEvidenceNumbers(eval.Tokens)
	if targetRat, ok := new(big.Rat).SetString(strings.TrimSpace(link.Value)); ok {
		for _, tok := range eval.Tokens {
			if evidenceTokenMatchesMetric(tok, targetRat) {
				eval.Matched = true
				break
			}
		}
	}
	return eval
}

func locateEvidenceTextInTarget(targetContent, needle string) (match string, startPtr, endPtr *int, line int) {
	if needle == "" {
		return "missing", nil, nil, 0
	}
	first := strings.Index(targetContent, needle)
	if first < 0 {
		return "missing", nil, nil, 0
	}
	if first+1 <= len(targetContent) && strings.Index(targetContent[first+1:], needle) >= 0 {
		return "multiple", nil, nil, 0
	}
	start := first
	end := first + len(needle)
	return "unique", &start, &end, evidenceLinkLine(targetContent, start)
}

func candidateContextExcerpt(content string, line int) string {
	if line <= 0 || content == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if line > len(lines) {
		return ""
	}
	from := max(0, line-2)
	to := min(len(lines), line+1)
	var parts []string
	for i := from; i < to; i++ {
		trimmed := strings.TrimRight(lines[i], " \t")
		if trimmed != "" || i == line-1 {
			parts = append(parts, trimmed)
		}
	}
	return excerptRunes(strings.Join(parts, "\n"), 320)
}

func listManuscriptComparisonLinksTx(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, projectID, versionID string) ([]manuscriptEvidenceLink, error) {
	rows, err := q.QueryContext(ctx, selectManuscriptEvidence+` ORDER BY l.ordinal ASC LIMIT ?`, projectID, versionID, maxManuscriptComparisonLinks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]manuscriptEvidenceLink, 0)
	for rows.Next() {
		link, err := scanManuscriptEvidence(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, link)
	}
	return items, rows.Err()
}

func (s *Store) evidenceReview(ctx context.Context, projectID, versionID string, beforeOrdinal int64) (evidenceReviewSummary, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	defer tx.Rollback()

	file, err := lookupWorkspaceVersion(ctx, tx, projectID, versionID)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	if !markdownPath(file.Path) {
		return evidenceReviewSummary{}, sql.ErrNoRows
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	currentLinks, err := listManuscriptComparisonLinksTx(ctx, tx, projectID, versionID)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	return s.evidenceReviewFromLoadedTx(ctx, tx, projectID, file, doc.Content, currentLinks, beforeOrdinal)
}

func (s *Store) evidenceReviewFromLoadedTx(
	ctx context.Context,
	tx *sql.Tx,
	projectID string,
	targetFile WorkspaceFile,
	targetContent string,
	currentLinks []manuscriptEvidenceLink,
	beforeOrdinal int64,
) (evidenceReviewSummary, error) {
	summary := evidenceReviewSummary{
		Linked: len(currentLinks),
		Items:  make([]evidenceReviewItem, 0),
	}
	type linkKey struct {
		taskID string
		metric string
		start  int
		end    int
	}
	satisfied := make(map[linkKey]bool, len(currentLinks))
	for _, link := range currentLinks {
		eval := evaluateComparisonLink(targetContent, link)
		if eval.HasNumbers {
			summary.Compared++
			if !eval.Matched {
				summary.Mismatched++
			}
		}
		if link.SourceChanged && !link.HistoricalSource {
			summary.SourceChangedCount++
		}
		satisfied[linkKey{
			taskID: link.TaskID,
			metric: link.Metric,
			start:  link.Start,
			end:    link.End,
		}] = true
	}

	var recentLinkedVer string
	err := tx.QueryRowContext(ctx, `
		SELECT w.version_id
		FROM workspace_versions w
		WHERE w.project_id = ? AND w.path = ? AND w.ordinal < ?
		  AND EXISTS (
		    SELECT 1 FROM manuscript_comparison_links l
		    WHERE l.project_id = w.project_id AND l.manuscript_version_id = w.version_id
		  )
		ORDER BY w.ordinal DESC
		LIMIT 1`,
		projectID, targetFile.Path, targetFile.ordinal,
	).Scan(&recentLinkedVer)
	if err != nil && err != sql.ErrNoRows {
		return evidenceReviewSummary{}, err
	}
	summary.RecentLinkedVersion = recentLinkedVer

	rows, err := tx.QueryContext(ctx, `
		SELECT l.ordinal, l.link_id, l.manuscript_version_id, mw.path,
		       l.task_id, l.metric, l.value, l.selected_text, l.start_byte, l.end_byte,
		       iv.path, l.input_version_id,
		       COALESCE((
		         SELECT lv.version_id FROM workspace_versions lv
		         WHERE lv.project_id = l.project_id AND lv.path = iv.path
		         ORDER BY lv.ordinal DESC LIMIT 1
		       ), '') AS latest_input_ver
		FROM manuscript_comparison_links l
		JOIN workspace_versions mw ON mw.project_id = l.project_id AND mw.version_id = l.manuscript_version_id
		JOIN workspace_versions iv ON iv.project_id = l.project_id AND iv.version_id = l.input_version_id
		WHERE l.project_id = ? AND mw.path = ? AND mw.ordinal <= ?
		  AND NOT EXISTS (
		    SELECT 1 FROM manuscript_evidence_reviews r
		    JOIN workspace_versions tv ON tv.project_id = r.project_id AND tv.version_id = r.target_version_id
		    WHERE r.project_id = l.project_id
		      AND r.source_link_id = l.link_id
		      AND tv.path = mw.path
		      AND tv.ordinal <= ?
		      AND r.action IN ('rebind', 'dismiss')
		  )
		  AND (
		    mw.ordinal < ?
		    OR (
		      l.manuscript_version_id = ?
		      AND l.input_version_id <> COALESCE((
		        SELECT lv2.version_id FROM workspace_versions lv2
		        WHERE lv2.project_id = l.project_id AND lv2.path = iv.path
		        ORDER BY lv2.ordinal DESC LIMIT 1
		      ), l.input_version_id)
		      AND NOT EXISTS (
		        SELECT 1 FROM manuscript_evidence_reviews rk
		        WHERE rk.project_id = l.project_id
		          AND rk.source_link_id = l.link_id
		          AND rk.target_version_id = l.manuscript_version_id
		          AND rk.action = 'keep_original'
		          AND rk.observed_input_version_id = (
		            SELECT lv3.version_id FROM workspace_versions lv3
		            WHERE lv3.project_id = l.project_id AND lv3.path = iv.path
		            ORDER BY lv3.ordinal DESC LIMIT 1
		          )
		      )
		    )
		  )
		ORDER BY l.ordinal DESC`,
		projectID, targetFile.Path, targetFile.ordinal, targetFile.ordinal, targetFile.ordinal, targetFile.VersionID,
	)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	defer rows.Close()

	var allPending []evidenceReviewItem
	for rows.Next() {
		var (
			ord                int64
			linkID, srcVerID   string
			srcPath, taskID    string
			metric, value, txt string
			origStart, origEnd int
			inPath, inVerID    string
			latestInVerID      string
		)
		if err := rows.Scan(&ord, &linkID, &srcVerID, &srcPath, &taskID, &metric, &value, &txt, &origStart, &origEnd, &inPath, &inVerID, &latestInVerID); err != nil {
			return evidenceReviewSummary{}, err
		}
		sameVer := srcVerID == targetFile.VersionID
		var (
			match            string
			startPtr, endPtr *int
			line             int
		)
		if sameVer {
			sCopy, eCopy := origStart, origEnd
			match = "unique"
			startPtr, endPtr = &sCopy, &eCopy
			line = evidenceLinkLine(targetContent, origStart)
		} else {
			match, startPtr, endPtr, line = locateEvidenceTextInTarget(targetContent, txt)
			if match == "unique" && startPtr != nil && endPtr != nil {
				if satisfied[linkKey{
					taskID: taskID,
					metric: metric,
					start:  *startPtr,
					end:    *endPtr,
				}] {
					continue
				}
			}
		}
		srcChanged := latestInVerID != "" && latestInVerID != inVerID
		var ctxExcerpt string
		if match == "unique" && line > 0 {
			ctxExcerpt = candidateContextExcerpt(targetContent, line)
		}
		allPending = append(allPending, evidenceReviewItem{
			SourceLinkID:          linkID,
			SourceOrdinal:         ord,
			SourceVersionID:       srcVerID,
			SourcePath:            srcPath,
			InputPath:             inPath,
			InputVersionID:        inVerID,
			LatestInputVersionID:  latestInVerID,
			TaskID:                taskID,
			Metric:                metric,
			Value:                 value,
			Text:                  txt,
			ContextExcerpt:        ctxExcerpt,
			Match:                 match,
			SourceChanged:         srcChanged,
			SameManuscriptVersion: sameVer,
			StartByte:             startPtr,
			EndByte:               endPtr,
			Line:                  line,
		})
	}
	if err := rows.Err(); err != nil {
		return evidenceReviewSummary{}, err
	}

	summary.PendingCount = len(allPending)
	for _, it := range allPending {
		if !it.SameManuscriptVersion && it.SourceChanged {
			summary.SourceChangedCount++
		}
	}

	filtered := allPending
	if beforeOrdinal > 0 {
		idx := 0
		for idx < len(filtered) && filtered[idx].SourceOrdinal >= beforeOrdinal {
			idx++
		}
		filtered = filtered[idx:]
	}
	if len(filtered) > evidenceReviewPageSize {
		page := filtered[:evidenceReviewPageSize]
		summary.Items = page
		summary.NextBefore = strconv.FormatInt(page[len(page)-1].SourceOrdinal, 10)
	} else {
		summary.Items = filtered
	}
	if summary.Items == nil {
		summary.Items = []evidenceReviewItem{}
	}
	return summary, nil
}
