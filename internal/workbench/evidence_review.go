package workbench

import (
	"context"
	"database/sql"
	"math/big"
	"strconv"
	"strings"
)

type evidenceReviewItem struct {
	SourceLinkID    string `json:"sourceLinkId"`
	SourceVersionID string `json:"sourceVersionId"`
	SourcePath      string `json:"sourcePath"`
	InputPath       string `json:"inputPath,omitempty"`
	InputVersionID  string `json:"inputVersionId"`
	TaskID          string `json:"taskId"`
	Metric          string `json:"metric"`
	Value           string `json:"value"`
	Text            string `json:"text"`
	Match           string `json:"match"`
	SourceChanged   bool   `json:"sourceChanged"`
	StartByte       *int   `json:"startByte,omitempty"`
	EndByte         *int   `json:"endByte,omitempty"`
	Line            int    `json:"line,omitempty"`
}

type evidenceReviewSummary struct {
	Linked              int                  `json:"linked"`
	Compared            int                  `json:"compared"`
	Mismatched          int                  `json:"mismatched"`
	PendingCount        int                  `json:"pendingCount"`
	SourceChangedCount  int                  `json:"sourceChangedCount"`
	RecentLinkedVersion string               `json:"recentLinkedVersionId,omitempty"`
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

func (s *Store) evidenceReview(ctx context.Context, projectID, versionID string) (evidenceReviewSummary, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	defer tx.Rollback()

	file, err := lookupWorkspaceVersion(ctx, tx, projectID, versionID)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	currentLinks, err := listManuscriptComparisonLinksTx(ctx, tx, projectID, versionID)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	return s.evidenceReviewFromLoadedTx(ctx, tx, projectID, file, doc.Content, currentLinks)
}

func (s *Store) evidenceReviewFromLoadedTx(
	ctx context.Context,
	tx *sql.Tx,
	projectID string,
	targetFile WorkspaceFile,
	targetContent string,
	currentLinks []manuscriptEvidenceLink,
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
		if link.SourceChanged {
			summary.SourceChangedCount++
		}
		satisfied[linkKey{
			taskID: link.TaskID,
			metric: link.Metric,
			start:  link.Start,
			end:    link.End,
		}] = true
	}

	var baseVersionID, basePath string
	err := tx.QueryRowContext(ctx, `
		SELECT w.version_id, w.path
		FROM workspace_versions w
		WHERE w.project_id = ? AND w.path = ? AND w.ordinal < ?
		  AND EXISTS (
		    SELECT 1 FROM manuscript_comparison_links l
		    WHERE l.project_id = w.project_id AND l.manuscript_version_id = w.version_id
		  )
		ORDER BY w.ordinal DESC
		LIMIT 1`,
		projectID, targetFile.Path, targetFile.ordinal,
	).Scan(&baseVersionID, &basePath)
	if err == sql.ErrNoRows {
		return summary, nil
	}
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	summary.RecentLinkedVersion = baseVersionID

	baseLinks, err := listManuscriptComparisonLinksTx(ctx, tx, projectID, baseVersionID)
	if err != nil {
		return evidenceReviewSummary{}, err
	}
	for _, baseLink := range baseLinks {
		match, startPtr, endPtr, line := locateEvidenceTextInTarget(targetContent, baseLink.Text)
		if match == "unique" && startPtr != nil && endPtr != nil {
			if satisfied[linkKey{
				taskID: baseLink.TaskID,
				metric: baseLink.Metric,
				start:  *startPtr,
				end:    *endPtr,
			}] {
				continue
			}
		}
		item := evidenceReviewItem{
			SourceLinkID:    baseLink.LinkID,
			SourceVersionID: baseVersionID,
			SourcePath:      basePath,
			InputPath:       baseLink.Input.Path,
			InputVersionID:  baseLink.Input.VersionID,
			TaskID:          baseLink.TaskID,
			Metric:          baseLink.Metric,
			Value:           baseLink.Value,
			Text:            baseLink.Text,
			Match:           match,
			SourceChanged:   baseLink.SourceChanged,
			StartByte:       startPtr,
			EndByte:         endPtr,
			Line:            line,
		}
		summary.Items = append(summary.Items, item)
		summary.PendingCount++
		if baseLink.SourceChanged {
			summary.SourceChangedCount++
		}
	}
	return summary, nil
}
