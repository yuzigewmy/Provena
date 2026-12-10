package workbench

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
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
		tickets = append(tickets, executor.RevisionTicket{
			TicketID:         fmt.Sprintf("tkt_%d_%s", i+1, shortRandID()),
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

func (s *Store) listRevisionTickets(ctx context.Context, projectID, reviewRunID string) ([]executor.RevisionTicket, error) {
	query := `SELECT ticket_id, finding_number, category, line_start, line_end, quote, finding, suggestion,
		evidence_required, recheck_status FROM revision_tickets WHERE project_id = ?`
	args := []any{projectID}
	if strings.TrimSpace(reviewRunID) != "" {
		query += ` AND review_run_id = ?`
		args = append(args, reviewRunID)
	}
	query += ` ORDER BY created_at DESC, finding_number ASC LIMIT 100`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []executor.RevisionTicket{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := []executor.RevisionTicket{}
	for rows.Next() {
		var t executor.RevisionTicket
		var evInt int
		if err := rows.Scan(&t.TicketID, &t.FindingNumber, &t.Category, &t.LineStart, &t.LineEnd,
			&t.Quote, &t.Finding, &t.Suggestion, &evInt, &t.RecheckStatus); err != nil {
			return nil, err
		}
		t.EvidenceRequired = evInt != 0
		out = append(out, t)
	}
	return out, rows.Err()
}
