package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const (
	claimLedgerPath               = "research/claim-ledger.md"
	redTeamPremortemPath          = "research/red-team-premortem.md"
	networkDatasetCardPath        = "research/network-dataset-card.md"
	networkSimulationProtocolPath = "research/network-simulation-protocol.md"
	negativeResultsPath           = "research/negative-results.md"
	rebuttalFaqPath               = "paper/rebuttal-faq.md"
	maxClaimLedgerIssues          = 30
)

type projectClaimLedgerIssue struct {
	Line    int    `json:"line"`
	ClaimID string `json:"claimId"`
	Message string `json:"message"`
}

type projectClaimLedgerSummary struct {
	Path                    string                    `json:"path"`
	VersionID               string                    `json:"versionId"`
	SHA256                  string                    `json:"sha256"`
	UpdatedAt               string                    `json:"updatedAt"`
	Total                   int                       `json:"total"`
	Verified                int                       `json:"verified"`
	Pending                 int                       `json:"pending"`
	Partial                 int                       `json:"partial"`
	Refuted                 int                       `json:"refuted"`
	UnverifiedEvidenceCount int                       `json:"unverifiedEvidenceCount"`
	Issues                  []projectClaimLedgerIssue `json:"issues"`
}

type projectMethodologyFile struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Path        string `json:"path"`
	Present     bool   `json:"present"`
	Recommended bool   `json:"recommended,omitempty"`
	VersionID   string `json:"versionId,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

var trackedMethodologyDocs = []struct {
	id    string
	label string
	path  string
}{
	{id: "brief", label: "研究简报", path: "research/brief.md"},
	{id: "contract", label: "研究契约", path: "research/contract.md"},
	{id: "claim-ledger", label: "主张-证据账本", path: claimLedgerPath},
	{id: "red-team-premortem", label: "红队预演清单", path: redTeamPremortemPath},
	{id: "network-dataset-card", label: "复杂网络数据集卡片", path: networkDatasetCardPath},
	{id: "network-simulation-protocol", label: "网络仿真协议", path: networkSimulationProtocolPath},
	{id: "experiment-plan", label: "实验计划", path: "research/experiment-plan.md"},
	{id: "negative-results", label: "负结果档案", path: negativeResultsPath},
	{id: "paper-narrative", label: "论文叙事", path: "paper/narrative.md"},
	{id: "chapter-table-plan", label: "章表计划", path: "paper/chapter-table-plan.md"},
	{id: "rebuttal-faq", label: "审稿回复台账", path: rebuttalFaqPath},
	{id: "manuscript-blackboard", label: "全稿共享一致性黑板", path: manuscriptBlackboardPath},
	{id: "lessons-learned", label: "项目避坑与经验蒸馏台账", path: lessonsLearnedPath},
}

func isTableSeparatorCell(cell string) bool {
	trimmed := strings.TrimSpace(cell)
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		if r != '-' && r != ':' && r != ' ' {
			return false
		}
	}
	return true
}

func splitMarkdownLedgerCells(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
		return nil, false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|")
	rawCells := strings.Split(inner, "|")
	cells := make([]string, len(rawCells))
	for i, c := range rawCells {
		cells[i] = strings.TrimSpace(c)
	}
	return cells, len(cells) >= 7
}

// parseClaimLedgerMarkdown deterministically summarizes a Claim-Evidence Ledger table.
func parseClaimLedgerMarkdown(content string) projectClaimLedgerSummary {
	summary := projectClaimLedgerSummary{
		Issues: make([]projectClaimLedgerIssue, 0),
	}
	var fenceMarker byte
	var fenceLen int

	for idx, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if marker, length, rest, ok := fenceLine(line); ok {
			if fenceLen == 0 {
				fenceMarker = marker
				fenceLen = length
			} else if marker == fenceMarker && length >= fenceLen && strings.TrimSpace(rest) == "" {
				fenceMarker = 0
				fenceLen = 0
			}
			continue
		}
		if fenceLen != 0 {
			continue
		}

		cells, ok := splitMarkdownLedgerCells(line)
		if !ok {
			continue
		}
		claimID := cells[0]
		lowerID := strings.ToLower(claimID)
		if claimID == "" || isTableSeparatorCell(claimID) ||
			lowerID == "claim id" || lowerID == "id" || claimID == "编号" ||
			claimID == "待补充" || claimID == "待补" {
			continue
		}

		summary.Total++
		evidence := cells[2]
		lowerEvidence := strings.ToLower(evidence)
		statusRaw := strings.ToLower(cells[6])

		switch {
		case strings.Contains(statusRaw, "已推翻") || strings.Contains(statusRaw, "证伪") ||
			strings.Contains(statusRaw, "refuted") || strings.Contains(statusRaw, "falsified"):
			summary.Refuted++
		case strings.Contains(statusRaw, "部分") || strings.Contains(statusRaw, "partial"):
			summary.Partial++
		case strings.Contains(statusRaw, "已证") || strings.Contains(statusRaw, "verified") ||
			strings.Contains(statusRaw, "confirmed") || strings.Contains(statusRaw, "supported"):
			summary.Verified++
			if evidence == "" || strings.Contains(evidence, "待补") || strings.Contains(lowerEvidence, "todo") || evidence == "-" || evidence == "—" {
				summary.UnverifiedEvidenceCount++
				if len(summary.Issues) < maxClaimLedgerIssues {
					summary.Issues = append(summary.Issues, projectClaimLedgerIssue{
						Line:    idx + 1,
						ClaimID: claimID,
						Message: fmt.Sprintf("账本第 %d 行主张「%s」标记为已证，但支撑证据缺失或仍含待补标记。", idx+1, claimID),
					})
				}
			}
		default:
			summary.Pending++
		}
	}
	return summary
}

func (s *Store) readProjectClaimLedger(ctx context.Context, tx *sql.Tx, projectID string) (*projectClaimLedgerSummary, error) {
	file, err := currentWorkspaceFile(ctx, tx, projectID, claimLedgerPath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return nil, err
	}
	parsed := parseClaimLedgerMarkdown(doc.Content)
	parsed.Path = file.Path
	parsed.VersionID = file.VersionID
	parsed.SHA256 = file.SHA256
	parsed.UpdatedAt = file.CreatedAt
	return &parsed, nil
}

func isMethodologyRecommendedForProject(docID string, project Project) bool {
	text := strings.ToLower(project.Title + " " + project.Goal + " " + project.Deliverables)
	isNetwork := strings.Contains(text, "network") || strings.Contains(text, "graph") ||
		strings.Contains(project.Title+project.Goal, "复杂网络") || strings.Contains(project.Title+project.Goal, "图网络")
	if docID == "network-dataset-card" || docID == "network-simulation-protocol" {
		return isNetwork
	}
	switch project.TemplateID {
	case "paper", "chinese_paper", "humanities_paper", "thesis", "course_paper", "course_report", "existing_materials":
		switch docID {
		case "brief", "claim-ledger", "paper-narrative", "chapter-table-plan", "manuscript-blackboard":
			return true
		}
	case "experiment", "market_research", "math_modeling", "big_data_contest":
		switch docID {
		case "brief", "claim-ledger", "experiment-plan", "negative-results", "red-team-premortem":
			return true
		}
	case "topic", "proposal", "full_research":
		switch docID {
		case "brief", "contract", "claim-ledger", "red-team-premortem", "experiment-plan", "paper-narrative":
			return true
		}
	case "automatic_review":
		switch docID {
		case "claim-ledger", "rebuttal-faq":
			return true
		}
	default:
		switch docID {
		case "brief", "claim-ledger":
			return true
		}
	}
	return false
}

func readProjectMethodologyFilesForProject(ctx context.Context, tx *sql.Tx, project Project) ([]projectMethodologyFile, error) {
	items, err := readProjectMethodologyFiles(ctx, tx, project.ProjectID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Recommended = items[i].Present || isMethodologyRecommendedForProject(items[i].ID, project)
	}
	return items, nil
}

func readProjectMethodologyFiles(ctx context.Context, tx *sql.Tx, projectID string) ([]projectMethodologyFile, error) {
	items := make([]projectMethodologyFile, 0, len(trackedMethodologyDocs))
	for _, spec := range trackedMethodologyDocs {
		entry := projectMethodologyFile{
			ID:    spec.id,
			Label: spec.label,
			Path:  spec.path,
		}
		file, err := currentWorkspaceFile(ctx, tx, projectID, spec.path)
		if err == nil {
			entry.Present = true
			entry.VersionID = file.VersionID
			entry.SHA256 = file.SHA256
			entry.UpdatedAt = file.CreatedAt
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		items = append(items, entry)
	}
	return items, nil
}
