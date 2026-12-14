package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"research-agent/internal/executor"
)

const (
	TicketProseOnly            = "prose_only"
	TicketRerunExperiment      = "rerun_experiment"
	TicketUpdateContractLedger = "update_contract_ledger"
)

var (
	errFabricatedMetricsInProseRevision = errors.New("prose-only revision attempted to alter quantitative experiment table metrics without rerun_experiment evidence")
	markdownTableNumberRe               = regexp.MustCompile(`[+-]?(?:\d+\.\d+|\d+%)`)
)

var rerunExperimentKeywords = []string{
	"补实验", "补充实验", "补跑", "重跑", "零模型", "null model", "ablation", "消融",
	"基线", "baseline", "敏感性", "sensitivity", "蒙特卡洛", "monte carlo", "bootstrap",
	"显著性检验", "p-value", "z-score", "更大规模", "larger dataset", "additional experiment",
	"rerun", "re-run", "statistical test", "confidence interval", "置信区间", "对照实验",
}

var updateContractKeywords = []string{
	"收缩主张", "缩小结论", "过度断言", "overclaim", "边界", "局限", "limitation", "scope",
	"claim ledger", "主张账本", "降级", "downgrade", "证伪", "refuted", "反例", "替代解释",
}

// compileRevisionTickets implements the FAROS feedback compiler (§5.6):
// classifies raw blind-review findings into strongly-typed RevisionTickets so
// prose revisions cannot silently fabricate new experiment numbers.
func compileRevisionTickets(findings []reviewFinding) []executor.RevisionTicket {
	return compileRevisionTicketsForRun("", findings)
}

func compileRevisionTicketsForRun(reviewRunID string, findings []reviewFinding) []executor.RevisionTicket {
	tickets := make([]executor.RevisionTicket, 0, len(findings))
	for i, f := range findings {
		combined := strings.ToLower(f.Finding + " " + f.Suggestion)
		category := TicketProseOnly
		evidenceReq := false

		if containsAnyNeedle(combined, rerunExperimentKeywords) {
			category = TicketRerunExperiment
			evidenceReq = true
		} else if containsAnyNeedle(combined, updateContractKeywords) {
			category = TicketUpdateContractLedger
		}

		lineStart := f.Line
		if lineStart < 1 {
			lineStart = 1
		}
		var ticketID string
		if strings.TrimSpace(reviewRunID) != "" {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%s|%s", reviewRunID, f.Number, lineStart, f.Quote, strings.TrimSpace(f.Finding))))
			ticketID = fmt.Sprintf("tkt_%d_%s", f.Number, hex.EncodeToString(sum[:6]))
		} else {
			ticketID = fmt.Sprintf("tkt_%d_%s", i+1, shortRandID())
		}
		tickets = append(tickets, executor.RevisionTicket{
			TicketID:         ticketID,
			ReviewRunID:      reviewRunID,
			FindingNumber:    f.Number,
			Category:         category,
			LineStart:        lineStart,
			LineEnd:          lineStart,
			Quote:            f.Quote,
			Finding:          f.Finding,
			Suggestion:       f.Suggestion,
			EvidenceRequired: evidenceReq,
			RecheckStatus:    "open",
		})
	}
	return tickets
}

func containsAnyNeedle(text string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(text, n) {
			return true
		}
	}
	return false
}

func shortRandID() string {
	s := rand.Text()
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// validateProseOnlyRevision ensures that when a revision pass has NO rerun_experiment
// tickets (all prose_only / update_contract_ledger), quantitative decimal/percentage
// values inside Markdown result tables remain byte-identical (FAROS anti-fabrication guard).
func validateProseOnlyRevision(oldMarkdown, newMarkdown string, tickets []executor.RevisionTicket) error {
	for _, t := range tickets {
		if t.Category == TicketRerunExperiment {
			return nil // Experiment rerun explicitly authorized with sandbox script execution
		}
	}
	oldTableNums := extractTableNumbers(oldMarkdown)
	if len(oldTableNums) == 0 {
		return nil
	}
	newTableNums := extractTableNumbers(newMarkdown)
	if len(oldTableNums) != len(newTableNums) {
		return fmt.Errorf("%w: 表格定量指标数量发生变化（原 %d 个 → 新 %d 个）", errFabricatedMetricsInProseRevision, len(oldTableNums), len(newTableNums))
	}
	for i := range oldTableNums {
		if oldTableNums[i] != newTableNums[i] {
			return fmt.Errorf("%w: 表格定量数值 %s 被改写为 %s（仅 prose_only 工单禁止修改实验数据）", errFabricatedMetricsInProseRevision, oldTableNums[i], newTableNums[i])
		}
	}
	return nil
}

func extractTableNumbers(markdown string) []string {
	var nums []string
	for _, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			continue
		}
		if strings.Contains(line, "---") {
			continue
		}
		nums = append(nums, markdownTableNumberRe.FindAllString(line, -1)...)
	}
	return nums
}

func (s *Store) saveRevisionTickets(ctx context.Context, projectID, reviewRunID string, tickets []executor.RevisionTicket) error {
	if len(tickets) == 0 {
		return nil
	}
	now := time.Now().UTC().Format(createdAtLayout)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range tickets {
		evInt := 0
		if t.EvidenceRequired {
			evInt = 1
		}
		status := t.RecheckStatus
		if status == "" {
			status = "open"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO revision_tickets
			(ticket_id, project_id, review_run_id, finding_number, category, line_start, line_end,
			 quote, finding, suggestion, evidence_required, recheck_status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(ticket_id) DO UPDATE SET recheck_status = excluded.recheck_status, updated_at = excluded.updated_at`,
			t.TicketID, projectID, reviewRunID, t.FindingNumber, t.Category, t.LineStart, t.LineEnd,
			t.Quote, t.Finding, t.Suggestion, evInt, status, now, now); err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return nil
			}
			return err
		}
	}
	return tx.Commit()
}

func splitReviewRunRound(reviewRunID string) (baseReviewID string, roundNum int, hasRound bool) {
	idx := strings.Index(reviewRunID, ":round:")
	if idx <= 0 {
		return reviewRunID, 0, false
	}
	n, err := strconv.Atoi(reviewRunID[idx+len(":round:"):])
	if err != nil || n < 1 {
		return reviewRunID, 0, false
	}
	return reviewRunID[:idx], n, true
}

func locateUniqueQuoteOnLine(content string, lineNumber int, quote string) (*int, *int, int) {
	if lineNumber < 1 || strings.TrimSpace(quote) == "" {
		return nil, nil, 0
	}
	lines := strings.Split(content, "\n")
	if lineNumber > len(lines) {
		return nil, nil, 0
	}
	lineText := strings.TrimSuffix(lines[lineNumber-1], "\r")
	matches := strings.Count(lineText, quote)
	if matches != 1 {
		return nil, nil, matches
	}
	lineByteOffset := 0
	for i := 0; i < lineNumber-1; i++ {
		lineByteOffset += len(lines[i]) + 1
	}
	rel := strings.Index(lineText, quote)
	if rel < 0 {
		return nil, nil, 0
	}
	start := lineByteOffset + rel
	end := start + len(quote)
	return &start, &end, 1
}

func (s *Store) listRevisionTickets(ctx context.Context, projectID, reviewRunID string) ([]executor.RevisionTicket, error) {
	query := `SELECT ticket_id, review_run_id, finding_number, category, line_start, line_end, quote, finding, suggestion,
		evidence_required, recheck_status FROM revision_tickets WHERE project_id = ?`
	args := []any{projectID}
	trimmedFilter := strings.TrimSpace(reviewRunID)
	if trimmedFilter != "" {
		if _, _, hasRound := splitReviewRunRound(trimmedFilter); hasRound {
			query += ` AND review_run_id = ?`
			args = append(args, trimmedFilter)
		} else {
			query += ` AND (review_run_id = ? OR review_run_id LIKE ?)`
			args = append(args, trimmedFilter, trimmedFilter+":round:%")
		}
	}
	query += ` ORDER BY created_at DESC, rowid DESC LIMIT 150`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []executor.RevisionTicket{}, nil
		}
		return nil, err
	}
	var rawTickets []executor.RevisionTicket
	for rows.Next() {
		var t executor.RevisionTicket
		var evInt int
		if err := rows.Scan(&t.TicketID, &t.ReviewRunID, &t.FindingNumber, &t.Category, &t.LineStart, &t.LineEnd,
			&t.Quote, &t.Finding, &t.Suggestion, &evInt, &t.RecheckStatus); err != nil {
			rows.Close()
			return nil, err
		}
		t.EvidenceRequired = evInt != 0
		rawTickets = append(rawTickets, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	msReviewCache := map[string]string{}
	autoReviewCache := map[string]*automaticReview{}
	docCache := map[string]WorkspaceDocument{}
	currentVersionByPath := map[string]string{}

	loadDoc := func(versionID string) (WorkspaceDocument, bool) {
		if versionID == "" {
			return WorkspaceDocument{}, false
		}
		if cached, ok := docCache[versionID]; ok {
			return cached, cached.VersionID != ""
		}
		f, fErr := s.workspaceVersion(ctx, projectID, versionID)
		if fErr != nil {
			docCache[versionID] = WorkspaceDocument{}
			return WorkspaceDocument{}, false
		}
		doc, dErr := s.readWorkspaceDocument(f)
		if dErr != nil {
			docCache[versionID] = WorkspaceDocument{}
			return WorkspaceDocument{}, false
		}
		docCache[versionID] = doc
		if _, seenPath := currentVersionByPath[f.Path]; !seenPath {
			if cur, cErr := s.workspaceFile(ctx, projectID, f.Path); cErr == nil {
				currentVersionByPath[f.Path] = cur.VersionID
			}
		}
		return doc, true
	}

	loadManuscriptReviewVersion := func(revID string) string {
		if v, ok := msReviewCache[revID]; ok {
			return v
		}
		var revVer string
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(review_version_id, '') FROM tasks WHERE project_id = ? AND task_id = ? AND COALESCE(automatic_review, 0) = 0`, projectID, revID).Scan(&revVer)
		if err != nil {
			revVer = ""
		}
		msReviewCache[revID] = revVer
		return revVer
	}

	loadAutoReview := func(revID string) *automaticReview {
		if cached, ok := autoReviewCache[revID]; ok {
			return cached
		}
		rev, rErr := readAutomaticReview(ctx, s.db, projectID, revID)
		if rErr != nil {
			autoReviewCache[revID] = nil
			return nil
		}
		autoReviewCache[revID] = &rev
		return &rev
	}

	lookupRecheckVerdict := func(revID string, findingNum int) string {
		if revID == "" || findingNum < 1 {
			return ""
		}
		var output string
		err := s.db.QueryRowContext(ctx, `
			SELECT t.markdown
			FROM finding_rechecks f
			JOIN selection_edits e ON e.project_id = f.project_id AND e.task_id = f.edit_id
			JOIN tasks t ON t.project_id = f.project_id AND t.task_id = f.task_id
			WHERE f.project_id = ? AND e.review_id = ? AND e.finding_number = ?
			  AND t.status = 'SUCCEEDED'
			ORDER BY t.ordinal DESC LIMIT 1
		`, projectID, revID, findingNum).Scan(&output)
		if err != nil || output == "" {
			return ""
		}
		var res findingRecheckResult
		if uErr := jsonParseRecheckVerdict(output, &res); uErr != nil {
			return ""
		}
		switch res.Verdict {
		case "RESOLVED":
			return "verified"
		case "UNVERIFIABLE":
			return "blocked"
		case "OPEN":
			return "open"
		default:
			return ""
		}
	}

	seenDedup := map[string]bool{}
	out := make([]executor.RevisionTicket, 0, len(rawTickets))

	for _, t := range rawTickets {
		baseID, roundNum, hasExplicitRound := splitReviewRunRound(t.ReviewRunID)
		t.ReviewID = baseID
		t.TargetStatus = "unresolved"

		if hasExplicitRound {
			t.ReviewKind = "automatic"
			t.RoundNumber = roundNum
			if ar := loadAutoReview(baseID); ar != nil && roundNum >= 1 && roundNum <= len(ar.Rounds) {
				rd := ar.Rounds[roundNum-1]
				t.SourceVersionID = rd.VersionID
				t.SourcePath = rd.Path
			}
		} else if msVer := loadManuscriptReviewVersion(baseID); msVer != "" {
			t.ReviewKind = "manuscript"
			t.SourceVersionID = msVer
		} else if ar := loadAutoReview(baseID); ar != nil {
			t.ReviewKind = "automatic"
			// Legacy table row without explicit :round:N — uniquely reverse-lookup across rounds without guessing by findingNumber alone!
			var matchedRounds []automaticReviewRound
			for _, rd := range ar.Rounds {
				if _, ok := loadDoc(rd.VersionID); !ok {
					continue
				}
				roundHasMatch := false
				for _, f := range rd.Findings {
					if f.Number == t.FindingNumber && f.Line == t.LineStart && f.Quote == t.Quote &&
						strings.TrimSpace(f.Finding) == strings.TrimSpace(t.Finding) {
						roundHasMatch = true
						break
					}
				}
				if roundHasMatch {
					matchedRounds = append(matchedRounds, rd)
				}
			}
			if len(matchedRounds) == 1 {
				t.RoundNumber = matchedRounds[0].Number
				t.SourceVersionID = matchedRounds[0].VersionID
				t.SourcePath = matchedRounds[0].Path
			} else if len(matchedRounds) > 1 {
				// >1 matching rounds: ambiguous! Refuse to guess by findingNumber.
				t.TargetStatus = "ambiguous"
			} else {
				t.TargetStatus = "unresolved"
			}
		}

		if t.SourceVersionID != "" {
			if doc, ok := loadDoc(t.SourceVersionID); ok {
				t.SourcePath = doc.Path
				if startB, endB, matches := locateUniqueQuoteOnLine(doc.Content, t.LineStart, t.Quote); matches == 1 {
					t.StartByte = startB
					t.EndByte = endB
					if currentVersionByPath[doc.Path] == doc.VersionID {
						t.TargetStatus = "resolved"
					} else {
						t.TargetStatus = "historical"
					}
				} else if matches > 1 {
					t.TargetStatus = "ambiguous"
				} else {
					t.TargetStatus = "unresolved"
				}
			} else {
				t.SourceVersionID = ""
				t.TargetStatus = "unresolved"
			}
		}

		if t.ReviewID != "" {
			if synced := lookupRecheckVerdict(t.ReviewID, t.FindingNumber); synced != "" {
				t.RecheckStatus = synced
			}
		}
		if t.RecheckStatus == "" {
			t.RecheckStatus = "open"
		}

		dedupKey := fmt.Sprintf("%s|%d|%s|%d|%d|%s|%s",
			t.ReviewID, t.RoundNumber, t.SourceVersionID, t.FindingNumber, t.LineStart, t.Quote, strings.TrimSpace(t.Finding))
		if seenDedup[dedupKey] {
			continue
		}
		seenDedup[dedupKey] = true
		out = append(out, t)
		if len(out) >= 100 {
			break
		}
	}
	return out, nil
}

func jsonParseRecheckVerdict(raw string, dst *findingRecheckResult) error {
	return json.Unmarshal([]byte(raw), dst)
}
