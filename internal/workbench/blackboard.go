package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const manuscriptBlackboardPath = "research/manuscript-blackboard.json"

// NotationEntry locks a global mathematical symbol across manuscript sections (PaperOrchestra §5.6).
type NotationEntry struct {
	Symbol           string   `json:"symbol"`
	Meaning          string   `json:"meaning"`
	FirstSection     string   `json:"firstSection,omitempty"`
	ForbiddenAliases []string `json:"forbiddenAliases,omitempty"`
}

// LockedTermEntry locks a canonical bilingual term and bans drifting variants.
type LockedTermEntry struct {
	Canonical         string   `json:"canonical"`
	English           string   `json:"english,omitempty"`
	ForbiddenVariants []string `json:"forbiddenVariants,omitempty"`
}

// CanonicalMetricEntry pins authoritative experiment numbers linked to claim-ledger.md.
type CanonicalMetricEntry struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Unit    string `json:"unit,omitempty"`
	ClaimID string `json:"claimId,omitempty"`
	Source  string `json:"source,omitempty"`
}

// ManuscriptBlackboard is the project-wide consistency ledger staged to
// .provena/MANUSCRIPT_BLACKBOARD.json before each drafting/revision step.
type ManuscriptBlackboard struct {
	NotationTable    []NotationEntry        `json:"notation_table"`
	LockedTerms      []LockedTermEntry      `json:"locked_terms"`
	CanonicalMetrics []CanonicalMetricEntry `json:"canonical_metrics"`
}

func emptyBlackboard() ManuscriptBlackboard {
	return ManuscriptBlackboard{
		NotationTable:    []NotationEntry{},
		LockedTerms:      []LockedTermEntry{},
		CanonicalMetrics: []CanonicalMetricEntry{},
	}
}

func (s *Store) loadProjectBlackboard(ctx context.Context, projectID string) (ManuscriptBlackboard, []byte, string, error) {
	return s.loadBlackboardWith(ctx, s.db, projectID)
}

func (s *Store) loadBlackboardWith(ctx context.Context, db workspaceQuery, projectID string) (ManuscriptBlackboard, []byte, string, error) {
	file, err := currentWorkspaceFile(ctx, db, projectID, manuscriptBlackboardPath)
	if errors.Is(err, sql.ErrNoRows) {
		bb := emptyBlackboard()
		raw, _ := json.MarshalIndent(bb, "", "  ")
		return bb, raw, "", nil
	}
	if err != nil {
		return emptyBlackboard(), nil, "", err
	}
	doc, err := s.readWorkspaceDocument(file)
	if err != nil {
		return emptyBlackboard(), nil, "", err
	}
	bb := emptyBlackboard()
	if err := json.Unmarshal([]byte(doc.Content), &bb); err != nil {
		return emptyBlackboard(), nil, "", fmt.Errorf("读取项目黑板: %w", err)
	}
	return bb, []byte(doc.Content), file.SHA256, nil
}

func (s *Store) saveProjectBlackboard(ctx context.Context, projectID string, bb ManuscriptBlackboard) (WorkspaceDocument, error) {
	if bb.NotationTable == nil {
		bb.NotationTable = []NotationEntry{}
	}
	if bb.LockedTerms == nil {
		bb.LockedTerms = []LockedTermEntry{}
	}
	if bb.CanonicalMetrics == nil {
		bb.CanonicalMetrics = []CanonicalMetricEntry{}
	}
	raw, err := json.MarshalIndent(bb, "", "  ")
	if err != nil {
		return WorkspaceDocument{}, err
	}
	content := string(raw) + "\n"
	baseSHA := ""
	if cur, err := s.workspaceFile(ctx, projectID, manuscriptBlackboardPath); err == nil {
		baseSHA = cur.SHA256
	}
	doc, err := s.saveWorkspaceDocument(ctx, projectID, manuscriptBlackboardPath, baseSHA, content)
	if err != nil {
		return WorkspaceDocument{}, err
	}
	s.setProjectBlackboardSHA(ctx, projectID, doc.SHA256)
	return doc, nil
}

// mergeBlackboardPatch validates and merges an out/blackboard-patch.json proposal
// into base. Conflicting symbol/metric redefinitions are rejected.
func mergeBlackboardPatch(base ManuscriptBlackboard, patchRaw []byte) (ManuscriptBlackboard, error) {
	var patch ManuscriptBlackboard
	if err := json.Unmarshal(patchRaw, &patch); err != nil {
		return base, fmt.Errorf("invalid blackboard-patch.json: %w", err)
	}
	merged := ManuscriptBlackboard{
		NotationTable:    append([]NotationEntry{}, base.NotationTable...),
		LockedTerms:      append([]LockedTermEntry{}, base.LockedTerms...),
		CanonicalMetrics: append([]CanonicalMetricEntry{}, base.CanonicalMetrics...),
	}

	existingSym := map[string]NotationEntry{}
	for _, n := range merged.NotationTable {
		existingSym[strings.TrimSpace(n.Symbol)] = n
	}
	for _, n := range patch.NotationTable {
		sym := strings.TrimSpace(n.Symbol)
		if sym == "" {
			continue
		}
		if prev, exists := existingSym[sym]; exists {
			if strings.TrimSpace(prev.Meaning) != "" && strings.TrimSpace(n.Meaning) != "" &&
				!strings.EqualFold(strings.TrimSpace(prev.Meaning), strings.TrimSpace(n.Meaning)) {
				return base, fmt.Errorf("全稿黑板符号冲突：符号 %q 已定义为「%s」，拒绝改写为「%s」", sym, prev.Meaning, n.Meaning)
			}
			continue
		}
		merged.NotationTable = append(merged.NotationTable, n)
		existingSym[sym] = n
	}

	existingTerm := map[string]bool{}
	for _, t := range merged.LockedTerms {
		existingTerm[strings.ToLower(strings.TrimSpace(t.Canonical))] = true
	}
	for _, t := range patch.LockedTerms {
		k := strings.ToLower(strings.TrimSpace(t.Canonical))
		if k == "" || existingTerm[k] {
			continue
		}
		merged.LockedTerms = append(merged.LockedTerms, t)
		existingTerm[k] = true
	}

	existingMetric := map[string]CanonicalMetricEntry{}
	for _, m := range merged.CanonicalMetrics {
		existingMetric[strings.ToLower(strings.TrimSpace(m.Label))] = m
	}
	for _, m := range patch.CanonicalMetrics {
		k := strings.ToLower(strings.TrimSpace(m.Label))
		if k == "" {
			continue
		}
		if prev, exists := existingMetric[k]; exists {
			if strings.TrimSpace(prev.Value) != "" && strings.TrimSpace(m.Value) != "" &&
				strings.TrimSpace(prev.Value) != strings.TrimSpace(m.Value) {
				return base, fmt.Errorf("全稿黑板核心指标冲突：「%s」权威真值为 %s，拒绝覆盖为 %s", m.Label, prev.Value, m.Value)
			}
			continue
		}
		merged.CanonicalMetrics = append(merged.CanonicalMetrics, m)
		existingMetric[k] = m
	}
	return merged, nil
}

var blackboardNumToken = regexp.MustCompile(`[+-]?(?:\d+(?:\.\d+)?|\.\d+)%?`)

// checkBlackboardDrift scans manuscript prose against ManuscriptBlackboard and
// returns deterministic diagnostics for notation, locked-term, and metric drift.
func checkBlackboardDrift(markdown string, bb ManuscriptBlackboard, stage string) []paperCheckDiagnostic {
	if len(bb.NotationTable) == 0 && len(bb.LockedTerms) == 0 && len(bb.CanonicalMetrics) == 0 {
		return nil
	}
	sev := "warning"
	if stage == "final" {
		sev = "error"
	}
	var diags []paperCheckDiagnostic
	var fenceMarker byte
	var fenceLen int

	for idx, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(raw)
		if marker, length, rest, ok := fenceLine(line); ok {
			if fenceLen == 0 {
				fenceMarker, fenceLen = marker, length
			} else if marker == fenceMarker && length >= fenceLen && strings.TrimSpace(rest) == "" {
				fenceMarker, fenceLen = 0, 0
			}
			continue
		}
		if fenceLen != 0 || line == "" {
			continue
		}
		lowerLine := strings.ToLower(line)
		lineNo := idx + 1

		for _, n := range bb.NotationTable {
			canonical := strings.TrimSpace(n.Symbol)
			for _, alias := range n.ForbiddenAliases {
				alias = strings.TrimSpace(alias)
				if alias == "" || alias == canonical {
					continue
				}
				re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_])` + regexp.QuoteMeta(alias) + `(?:$|[^A-Za-z0-9_])`)
				if re.MatchString(line) {
					diags = append(diags, paperCheckDiagnostic{
						Line:     lineNo,
						Severity: sev,
						Rule:     "blackboard_notation_drift",
						Message:  fmt.Sprintf("第 %d 行出现与全稿黑板冲突的符号「%s」，请统一使用「%s」（%s）。", lineNo, alias, canonical, n.Meaning),
					})
				}
			}
		}

		for _, lt := range bb.LockedTerms {
			canonical := strings.TrimSpace(lt.Canonical)
			for _, variant := range lt.ForbiddenVariants {
				variant = strings.TrimSpace(variant)
				if variant != "" && !strings.EqualFold(variant, canonical) && strings.Contains(lowerLine, strings.ToLower(variant)) {
					diags = append(diags, paperCheckDiagnostic{
						Line:     lineNo,
						Severity: "warning",
						Rule:     "blackboard_term_drift",
						Message:  fmt.Sprintf("第 %d 行出现非标准术语变体「%s」，全稿黑板已锁定为「%s」。", lineNo, variant, canonical),
					})
				}
			}
		}

		for _, m := range bb.CanonicalMetrics {
			label := strings.TrimSpace(m.Label)
			val := strings.TrimSpace(m.Value)
			if label == "" || val == "" {
				continue
			}
			if strings.Contains(lowerLine, strings.ToLower(label)) {
				nums := blackboardNumToken.FindAllString(line, -1)
				if len(nums) > 0 {
					found := false
					for _, tok := range nums {
						if tok == val {
							found = true
							break
						}
					}
					if !found {
						diags = append(diags, paperCheckDiagnostic{
							Line:     lineNo,
							Severity: sev,
							Rule:     "blackboard_metric_drift",
							Message:  fmt.Sprintf("第 %d 行提及黑板指标「%s」，但行内数值 %v 未包含权威真值「%s」。", lineNo, label, nums, val),
						})
					}
				}
			}
		}
		if len(diags) >= 40 {
			break
		}
	}
	return diags
}

func blackboardDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum[:])
}
