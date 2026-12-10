package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

const (
	ProjectBlackboardWorkspacePath = "research/manuscript-blackboard.json"
	ProjectLessonsWorkspacePath    = "research/lessons-learned.md"
	ProjectClaimLedgerPath         = "research/claim-ledger.md"
)

type BlackboardNotation struct {
	Symbol           string   `json:"symbol"`
	Meaning          string   `json:"meaning,omitempty"`
	FirstSection     string   `json:"first_section,omitempty"`
	ForbiddenAliases []string `json:"forbidden_aliases,omitempty"`
}

type BlackboardTerm struct {
	Canonical        string   `json:"canonical"`
	ForbiddenAliases []string `json:"forbidden_aliases,omitempty"`
}

type BlackboardMetric struct {
	ID              string   `json:"id,omitempty"`
	Label           string   `json:"label"`
	Value           string   `json:"value"`
	Aliases         []string `json:"aliases,omitempty"`
	ForbiddenValues []string `json:"forbidden_values,omitempty"`
}

// ManuscriptBlackboard locks cross-section mathematical notation, canonical terminology,
// and authoritative metrics across incremental drafting and revision steps (§5.6).
type ManuscriptBlackboard struct {
	NotationTable    []BlackboardNotation `json:"notation_table,omitempty"`
	LockedTerms      []BlackboardTerm     `json:"locked_terms,omitempty"`
	CanonicalMetrics []BlackboardMetric   `json:"canonical_metrics,omitempty"`
}

func (b ManuscriptBlackboard) IsEmpty() bool {
	return len(b.NotationTable) == 0 && len(b.LockedTerms) == 0 && len(b.CanonicalMetrics) == 0
}

// SkillsForWorkflowTask deterministically maps a project template and workflow stage to the compact
// set of upper-layer skills mounted into the sandbox (§5.2).
func SkillsForWorkflowTask(templateID, stepKey string, hasNetworkFiles bool) []string {
	tpl := strings.ToLower(strings.TrimSpace(templateID))
	step := strings.ToLower(strings.TrimSpace(stepKey))

	var skills []string
	add := func(names ...string) {
		for _, n := range names {
			if n != "" && !slices.Contains(skills, n) {
				skills = append(skills, n)
			}
		}
	}

	switch {
	case tpl == "topic" || strings.HasPrefix(step, "topic"):
		add("research-topic", "working-backwards")
	case tpl == "literature_review" || strings.Contains(step, "literature") || strings.Contains(step, "review_draft"):
		add("lit-synthesis", "claim-ledger")
	case tpl == "experiment" || tpl == "market_research" || strings.Contains(step, "experiment") || strings.Contains(step, "survey"):
		add("experiment-design", "claim-ledger")
	case tpl == "math_modeling" || tpl == "big_data_contest" || strings.HasPrefix(tpl, "patent") || strings.HasPrefix(tpl, "software"):
		add("contest-and-ip", "publication-figure", "manuscript-audit")
	case strings.Contains(step, "blind_review") || strings.Contains(step, "manuscript_review"):
		add("manuscript-audit")
	case strings.Contains(step, "revision") || strings.Contains(step, "recheck"):
		add("manuscript-audit", "academic-paper")
	default:
		add("academic-paper", "section-drafting", "claim-ledger", "manuscript-audit")
	}

	if strings.Contains(step, "figure") || strings.Contains(step, "plot") || strings.Contains(step, "visual") || strings.Contains(step, "diagram") {
		add("publication-figure")
	}
	if hasNetworkFiles || strings.Contains(tpl, "network") {
		add("complex-networks")
	}
	return skills
}

func (s *Store) LoadProjectBlackboard(ctx context.Context, projectID string) (ManuscriptBlackboard, string, error) {
	wf, err := s.workspaceFile(ctx, projectID, ProjectBlackboardWorkspacePath)
	if errors.Is(err, sql.ErrNoRows) {
		return ManuscriptBlackboard{}, "", nil
	}
	if err != nil {
		return ManuscriptBlackboard{}, "", err
	}
	doc, err := s.readWorkspaceDocument(wf)
	if err != nil {
		return ManuscriptBlackboard{}, "", err
	}
	var bb ManuscriptBlackboard
	if strings.TrimSpace(doc.Content) != "" {
		if err := json.Unmarshal([]byte(doc.Content), &bb); err != nil {
			return ManuscriptBlackboard{}, wf.SHA256, fmt.Errorf("invalid %s JSON: %w", ProjectBlackboardWorkspacePath, err)
		}
	}
	return bb, wf.SHA256, nil
}

func (s *Store) SaveProjectBlackboard(ctx context.Context, projectID string, bb ManuscriptBlackboard) (WorkspaceDocument, error) {
	if _, err := s.getProject(ctx, projectID); err != nil {
		return WorkspaceDocument{}, err
	}
	raw, err := json.MarshalIndent(bb, "", "  ")
	if err != nil {
		return WorkspaceDocument{}, err
	}
	content := string(raw) + "\n"
	_, baseSHA, err := s.LoadProjectBlackboard(ctx, projectID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkspaceDocument{}, err
	}
	return s.saveWorkspaceDocument(ctx, projectID, ProjectBlackboardWorkspacePath, baseSHA, content)
}

var goTupleDefPattern = regexp.MustCompile(`(\\(?:mathcal|mathbf|mathbb|mathrm)\{[A-Za-z]+\}|[A-Za-z])\s*=\s*\(\s*([^()=\n]{1,64}?)\s*\)`)

func compactMathExpr(s string) string {
	s = strings.Trim(strings.TrimSpace(s), "$")
	var b strings.Builder
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\r' && r != '\n' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// MergeBlackboardPatch validates proposed `out/blackboard-patch.json` entries against the existing
// project blackboard, returning conflict defect messages if an already-locked symbol or metric is redefined.
func MergeBlackboardPatch(existing, patch ManuscriptBlackboard) (ManuscriptBlackboard, []string) {
	merged := ManuscriptBlackboard{
		NotationTable:    slices.Clone(existing.NotationTable),
		LockedTerms:      slices.Clone(existing.LockedTerms),
		CanonicalMetrics: slices.Clone(existing.CanonicalMetrics),
	}
	var conflicts []string

	for _, pn := range patch.NotationTable {
		sym := strings.TrimSpace(pn.Symbol)
		if sym == "" {
			continue
		}
		pTuple := goTupleDefPattern.FindStringSubmatch(strings.Trim(sym, "$"))
		foundIdx := -1
		for i, en := range merged.NotationTable {
			if compactMathExpr(en.Symbol) == compactMathExpr(sym) {
				foundIdx = i
				break
			}
			if pTuple != nil && strings.Contains(pTuple[2], ",") {
				eTuple := goTupleDefPattern.FindStringSubmatch(strings.Trim(en.Symbol, "$"))
				if eTuple != nil && compactMathExpr(eTuple[1]) == compactMathExpr(pTuple[1]) &&
					compactMathExpr(eTuple[2]) != compactMathExpr(pTuple[2]) {
					conflicts = append(conflicts, fmt.Sprintf("blackboard-patch.json 试图将已锁定符号 %q 重定义为冲突形式 %q", en.Symbol, sym))
					foundIdx = -2
					break
				}
			}
		}
		if foundIdx == -2 {
			continue
		}
		if foundIdx >= 0 {
			for _, fa := range pn.ForbiddenAliases {
				if trimmed := strings.TrimSpace(fa); trimmed != "" && !slices.Contains(merged.NotationTable[foundIdx].ForbiddenAliases, trimmed) {
					merged.NotationTable[foundIdx].ForbiddenAliases = append(merged.NotationTable[foundIdx].ForbiddenAliases, trimmed)
				}
			}
			continue
		}
		merged.NotationTable = append(merged.NotationTable, pn)
	}

	for _, pt := range patch.LockedTerms {
		canon := strings.TrimSpace(pt.Canonical)
		if canon == "" {
			continue
		}
		conflict := false
		foundIdx := -1
		for i, et := range merged.LockedTerms {
			if strings.EqualFold(strings.TrimSpace(et.Canonical), canon) {
				foundIdx = i
				break
			}
			for _, fa := range et.ForbiddenAliases {
				if strings.EqualFold(strings.TrimSpace(fa), canon) {
					conflicts = append(conflicts, fmt.Sprintf("blackboard-patch.json 拟锁定术语 %q 与既有禁用别名冲突（标准术语为 %q）", canon, et.Canonical))
					conflict = true
					break
				}
			}
		}
		if conflict {
			continue
		}
		if foundIdx >= 0 {
			for _, fa := range pt.ForbiddenAliases {
				if trimmed := strings.TrimSpace(fa); trimmed != "" && !slices.Contains(merged.LockedTerms[foundIdx].ForbiddenAliases, trimmed) {
					merged.LockedTerms[foundIdx].ForbiddenAliases = append(merged.LockedTerms[foundIdx].ForbiddenAliases, trimmed)
				}
			}
			continue
		}
		merged.LockedTerms = append(merged.LockedTerms, pt)
	}

	for _, pm := range patch.CanonicalMetrics {
		label := strings.TrimSpace(pm.Label)
		val := strings.TrimSpace(pm.Value)
		if label == "" || val == "" {
			continue
		}
		foundIdx := -1
		conflict := false
		for i, em := range merged.CanonicalMetrics {
			sameID := pm.ID != "" && strings.EqualFold(strings.TrimSpace(em.ID), strings.TrimSpace(pm.ID))
			sameLabel := strings.EqualFold(strings.TrimSpace(em.Label), label)
			if sameID || sameLabel {
				if strings.TrimSpace(em.Value) != "" && strings.TrimSpace(em.Value) != val {
					conflicts = append(conflicts, fmt.Sprintf("blackboard-patch.json 试图将已锁定指标 %q 的真值从 %s 改为 %s", em.Label, em.Value, val))
					conflict = true
					break
				}
				foundIdx = i
				break
			}
		}
		if conflict {
			continue
		}
		if foundIdx < 0 {
			merged.CanonicalMetrics = append(merged.CanonicalMetrics, pm)
		}
	}

	return merged, conflicts
}

type StepHarvestRequest struct {
	Spec                executor.TaskSpec
	TargetWorkspacePath string // e.g. "paper/manuscript.md"
	CheckStage          string // "plan" | "draft" | "final" | "" (empty skips section structure check)
	PythonExecutable    string // Optional Python binary for host clean check_manuscript.py re-verification
	QuorumVerifier      *literature.QuorumVerifier
	OnEvent             func(executor.ExecEvent)
}

type SavedArtifactReceipt struct {
	RelPath       string `json:"relPath"`
	WorkspacePath string `json:"workspacePath,omitempty"`
	VersionID     string `json:"versionId,omitempty"`
	SHA256        string `json:"sha256"`
	Size          int    `json:"size"`
}

type StepHarvestResult struct {
	ExecResult      executor.ExecResult    `json:"execResult"`
	DeliverableDoc  WorkspaceDocument      `json:"deliverableDoc"`
	VerifiedNewDOIs []string               `json:"verifiedNewDois,omitempty"`
	BlackboardSaved bool                   `json:"blackboardSaved"`
	LessonRecorded  bool                   `json:"lessonRecorded"`
	SavedArtifacts  []SavedArtifactReceipt `json:"savedArtifacts,omitempty"`
}

// ExecuteAndHarvestStep orchestrates the complete §5 single-step closed loop:
//  1. Mounts project blackboard, verified sources, claim ledger, and lessons-learned into the sandbox;
//  2. Runs the CLI/HTTP engine with post-sandbox 3-library 2/3 citation quorum + abstract-claim alignment,
//     blackboard patch verification, paired figure source validation, and host clean check_manuscript.py re-verification;
//  3. Automatically triggers `--resume` warm self-repair (up to 2 rounds) on any gate defect;
//  4. Atomically commits verified new citations, merged blackboard, primary deliverable (stamped with generator_model),
//     companion artifacts, distilled lessons-learned, and immutable executor_runs receipt in one SQLite transaction.
func (s *Store) ExecuteAndHarvestStep(ctx context.Context, req StepHarvestRequest) (StepHarvestResult, error) {
	projectID := strings.TrimSpace(req.Spec.ProjectID)
	if projectID == "" {
		return StepHarvestResult{}, errors.New("projectId is required")
	}
	if _, err := s.getProject(ctx, projectID); err != nil {
		return StepHarvestResult{}, err
	}
	rt, err := s.ExecutorRuntime()
	if err != nil {
		return StepHarvestResult{}, err
	}

	existingBB, _, err := s.LoadProjectBlackboard(ctx, projectID)
	if err != nil {
		return StepHarvestResult{}, err
	}
	existingCitations, err := s.listCitations(ctx, projectID, 0, 500)
	if err != nil {
		return StepHarvestResult{}, err
	}

	citationsByKey := make(map[string]literature.Work, len(existingCitations))
	type verifiedSourceEntry struct {
		CiteKey  string   `json:"citeKey"`
		DOI      string   `json:"doi"`
		Title    string   `json:"title,omitempty"`
		Year     int      `json:"year,omitempty"`
		Authors  []string `json:"authors,omitempty"`
		Abstract string   `json:"abstract,omitempty"`
	}
	verifiedList := make([]verifiedSourceEntry, 0, len(existingCitations))
	for _, c := range existingCitations {
		key := citationKey(c.DOI)
		citationsByKey[strings.ToLower(key)] = c.Work
		verifiedList = append(verifiedList, verifiedSourceEntry{
			CiteKey:  key,
			DOI:      c.DOI,
			Title:    c.Title,
			Year:     c.Year,
			Authors:  c.Authors,
			Abstract: c.Abstract,
		})
	}

	spec := req.Spec
	if len(spec.BlackboardJSON) == 0 && !existingBB.IsEmpty() {
		spec.BlackboardJSON, _ = json.MarshalIndent(existingBB, "", "  ")
	}
	if len(spec.VerifiedSourcesJSON) == 0 && len(verifiedList) > 0 {
		spec.VerifiedSourcesJSON, _ = json.MarshalIndent(verifiedList, "", "  ")
	}

	var ledgerContent string
	if wf, lErr := s.workspaceFile(ctx, projectID, ProjectClaimLedgerPath); lErr == nil {
		if doc, rErr := s.readWorkspaceDocument(wf); rErr == nil {
			ledgerContent = doc.Content
			if !hasWorkspaceSnapshotPath(spec.WorkspaceFiles, ProjectClaimLedgerPath) {
				spec.WorkspaceFiles = append(spec.WorkspaceFiles, executor.VersionedFile{
					Path:      ProjectClaimLedgerPath,
					VersionID: wf.VersionID,
					SHA256:    wf.SHA256,
					Content:   []byte(doc.Content),
				})
			}
		}
	}
	if wf, lesErr := s.workspaceFile(ctx, projectID, ProjectLessonsWorkspacePath); lesErr == nil {
		if doc, rErr := s.readWorkspaceDocument(wf); rErr == nil {
			if !hasWorkspaceSnapshotPath(spec.WorkspaceFiles, ProjectLessonsWorkspacePath) {
				spec.WorkspaceFiles = append(spec.WorkspaceFiles, executor.VersionedFile{
					Path:      ProjectLessonsWorkspacePath,
					VersionID: wf.VersionID,
					SHA256:    wf.SHA256,
					Content:   []byte(doc.Content),
				})
			}
		}
	}

	// Ensure standard primary & optional harvested contracts are registered.
	if len(spec.ExpectedOutputs) == 0 {
		spec.ExpectedOutputs = []executor.OutputContract{
			{RelPath: "out/deliverable.md", Required: true},
		}
	}
	spec.ExpectedOutputs = ensureOptionalHarvestContracts(spec.ExpectedOutputs)

	verifier := req.QuorumVerifier
	if verifier == nil {
		verifier = literature.NewQuorumVerifier(literature.QuorumConfig{})
	}
	pythonBin := resolveHarvesterPython(req.PythonExecutable)
	agentsRoot := s.effectiveAgentsRoot()

	var (
		gateMu              sync.Mutex
		verifiedNewByDOI    = make(map[string]literature.VerifiedWork)
		aliasKeyToCanonical = make(map[string]string)
		mergedBlackboard    = existingBB
		blackboardChanged   bool
		firstIntercepted    []string
		finalDeliverableMD  string
		artifactFiles       []executor.HarvestedFile
	)

	callerGate := spec.GateValidator
	spec.GateValidator = func(gateCtx context.Context, sbx *executor.Sandbox, outputs map[string]executor.HarvestedFile) ([]string, error) {
		var defects []string

		primaryRel := primaryRequiredOutputRel(spec.ExpectedOutputs)
		rawPrimary := outputs[primaryRel].Content
		if len(rawPrimary) > 0 && !utf8.Valid(rawPrimary) {
			return []string{fmt.Sprintf("交付文件 %s 不是合法的 UTF-8 文本", primaryRel)}, nil
		}
		manuscriptText := string(rawPrimary)

		// 1. Validate optional out/blackboard-patch.json against locked project blackboard.
		candidateBB := existingBB
		bbChangedLocal := false
		if patchFile, hasPatch := outputs["out/blackboard-patch.json"]; hasPatch && len(bytes.TrimSpace(patchFile.Content)) > 0 {
			var patch ManuscriptBlackboard
			if uErr := json.Unmarshal(patchFile.Content, &patch); uErr != nil {
				defects = append(defects, fmt.Sprintf("out/blackboard-patch.json JSON 格式无效: %v", uErr))
			} else {
				merged, bbConflicts := MergeBlackboardPatch(existingBB, patch)
				if len(bbConflicts) > 0 {
					defects = append(defects, bbConflicts...)
				} else {
					candidateBB = merged
					bbChangedLocal = !patch.IsEmpty()
				}
			}
		}

		// 2. Verify out/discovered-citations.json via 3-library 2/3 quorum + abstract-claim alignment (§5.3).
		localAliasMap := make(map[string]string)
		localAllowedKeys := make(map[string]literature.Work, len(citationsByKey))
		for k, w := range citationsByKey {
			localAllowedKeys[k] = w
		}

		if discFile, hasDisc := outputs["out/discovered-citations.json"]; hasDisc && len(bytes.TrimSpace(discFile.Content)) > 0 {
			var candidates []literature.CandidateCitation
			if uErr := json.Unmarshal(discFile.Content, &candidates); uErr != nil {
				defects = append(defects, fmt.Sprintf("out/discovered-citations.json JSON 解析失败: %v", uErr))
			} else {
				for idx, cand := range candidates {
					// Gather any manuscript lines citing cand.CiteKey or cand.DOI for entailment checking.
					candKey := strings.TrimPrefix(strings.TrimSpace(cand.CiteKey), "@")
					cand.ClaimLines = collectCitingSentences(manuscriptText, candKey, cand.DOI)

					gateMu.Lock()
					normKey := strings.ToLower(strings.TrimSpace(cand.DOI) + "|" + strings.TrimSpace(cand.ArXivID))
					cachedVW, alreadyOK := verifiedNewByDOI[normKey]
					gateMu.Unlock()

					var vw literature.VerifiedWork
					var vErr error
					if alreadyOK {
						vw = cachedVW
						if len(cand.ClaimLines) > 0 {
							vErr = literature.VerifyClaimAlignment(vw.Work, cand.ClaimLines...)
						}
					} else {
						vw, vErr = verifier.VerifyCandidate(gateCtx, cand)
						if vErr == nil {
							gateMu.Lock()
							verifiedNewByDOI[normKey] = vw
							verifiedNewByDOI[vw.DOI] = vw
							gateMu.Unlock()
						}
					}
					if vErr != nil {
						defects = append(defects, fmt.Sprintf("新发现文献 #%d (%s) 未通过三库 2/3 交叉验真或摘要对齐: %v",
							idx+1, firstNonEmpty(cand.DOI, cand.ArXivID, cand.Title), vErr))
						continue
					}
					canonKey := citationKey(vw.DOI)
					localAllowedKeys[strings.ToLower(canonKey)] = vw.Work
					if candKey != "" && !strings.EqualFold(candKey, canonKey) {
						localAliasMap[candKey] = canonKey
						localAllowedKeys[strings.ToLower(candKey)] = vw.Work
					}
				}
			}
		}

		// 3. Check abstract-claim alignment for existing project citations cited in manuscriptText.
		if strings.TrimSpace(manuscriptText) != "" {
			for lowerKey, work := range localAllowedKeys {
				citingLines := collectCitingSentences(manuscriptText, lowerKey, work.DOI)
				if len(citingLines) > 0 {
					if alignErr := literature.VerifyClaimAlignment(work, citingLines...); alignErr != nil {
						defects = append(defects, fmt.Sprintf("引文主张错配（citation_claim_mismatch，引用键 @%s）: %v", lowerKey, alignErr))
					}
				}
			}
		}

		// Normalize alias citation keys to canonical [@ref-<hex>] before running manuscript audit.
		normalizedManuscript := rewriteCitationAliases(manuscriptText, localAliasMap)

		// 4. Validate paired editable figure sources in out/artifacts/ when publication-figure is active.
		harvestedArtifacts, artDefects := collectAndValidateSandboxArtifacts(sbx, slices.Contains(spec.Skills, "publication-figure"))
		defects = append(defects, artDefects...)

		// 5. Re-verify using the HOST's clean original check_manuscript.py (never the sandbox copy!)
		//    plus deterministic Go blackboard/verb checks so bare no-Python machines stay 100% protected.
		if strings.HasSuffix(strings.ToLower(primaryRel), ".md") && strings.TrimSpace(normalizedManuscript) != "" {
			allowedKeySlice := make([]string, 0, len(localAllowedKeys))
			for k := range localAllowedKeys {
				allowedKeySlice = append(allowedKeySlice, k)
			}
			scriptDefects, scriptErr := runHostSealedManuscriptAudit(
				gateCtx,
				pythonBin,
				agentsRoot,
				normalizedManuscript,
				req.CheckStage,
				allowedKeySlice,
				ledgerContent,
				candidateBB,
			)
			if scriptErr != nil {
				return nil, scriptErr
			}
			defects = append(defects, scriptDefects...)
		}

		if callerGate != nil {
			extraDefects, fatalErr := callerGate(gateCtx, sbx, outputs)
			if fatalErr != nil {
				return nil, fatalErr
			}
			defects = append(defects, extraDefects...)
		}

		gateMu.Lock()
		if len(defects) > 0 && len(firstIntercepted) == 0 {
			firstIntercepted = slices.Clone(defects)
		}
		if len(defects) == 0 {
			aliasKeyToCanonical = localAliasMap
			mergedBlackboard = candidateBB
			blackboardChanged = bbChangedLocal
			finalDeliverableMD = normalizedManuscript
			artifactFiles = harvestedArtifacts
		}
		gateMu.Unlock()

		return defects, nil
	}

	execRes, runErr := rt.Run(ctx, spec, req.OnEvent)
	if runErr != nil {
		return StepHarvestResult{}, runErr
	}

	// Deduplicate newly verified works by canonical DOI.
	uniqueVerifiedWorks := make([]literature.VerifiedWork, 0, len(verifiedNewByDOI))
	seenDOI := make(map[string]bool)
	for _, vw := range verifiedNewByDOI {
		if vw.DOI == "" || seenDOI[vw.DOI] {
			continue
		}
		if _, alreadyInProject := citationsByKey[strings.ToLower(citationKey(vw.DOI))]; alreadyInProject {
			continue
		}
		seenDOI[vw.DOI] = true
		uniqueVerifiedWorks = append(uniqueVerifiedWorks, vw)
	}
	slices.SortFunc(uniqueVerifiedWorks, func(a, b literature.VerifiedWork) int {
		return strings.Compare(a.DOI, b.DOI)
	})

	_ = aliasKeyToCanonical
	targetPath := strings.TrimSpace(req.TargetWorkspacePath)
	if targetPath == "" {
		targetPath = "paper/deliverable.md"
	}

	// §5.4 Single SQLite atomic write transaction committing all 6 harvest outputs!
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StepHarvestResult{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(createdAtLayout)

	// (1) Commit newly verified 2/3-quorum citations into literature_citations.
	newDOIs := make([]string, 0, len(uniqueVerifiedWorks))
	for _, vw := range uniqueVerifiedWorks {
		metaBytes, mErr := json.Marshal(vw.Work)
		if mErr != nil {
			return StepHarvestResult{}, mErr
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO literature_citations
			(project_id, doi, metadata_json, verified_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (project_id, doi) DO UPDATE SET metadata_json = excluded.metadata_json`,
			projectID, vw.DOI, string(metaBytes), now); err != nil {
			return StepHarvestResult{}, err
		}
		newDOIs = append(newDOIs, vw.DOI)
	}

	// (2) Commit merged MANUSCRIPT_BLACKBOARD.json if updated.
	bbSaved := false
	if blackboardChanged {
		bbRaw, mErr := json.MarshalIndent(mergedBlackboard, "", "  ")
		if mErr != nil {
			return StepHarvestResult{}, mErr
		}
		bbContent := string(bbRaw) + "\n"
		if _, err := s.upsertWorkspaceFileInTx(ctx, tx, projectID, ProjectBlackboardWorkspacePath, bbContent, ""); err != nil {
			return StepHarvestResult{}, err
		}
		bbSaved = true
	}

	// (3) Commit primary deliverable to workspace_versions + objects/SHA-256 and stamp generator_model.
	primaryRel := primaryRequiredOutputRel(spec.ExpectedOutputs)
	deliverableContent := finalDeliverableMD
	if deliverableContent == "" {
		deliverableContent = string(execRes.Outputs[primaryRel].Content)
	}
	savedDeliverable, err := s.upsertWorkspaceFileInTx(ctx, tx, projectID, targetPath, deliverableContent, execRes.ResolvedModel)
	if err != nil {
		return StepHarvestResult{}, err
	}

	// (4) Commit companion computation scripts, CSVs, and paired editable/rendered figures from out/artifacts/.
	savedArtifacts := make([]SavedArtifactReceipt, 0, len(artifactFiles))
	for _, af := range artifactFiles {
		cleanSub := strings.TrimPrefix(af.RelPath, "out/")
		if utf8.Valid(af.Content) && isTextWorkspaceArtifact(cleanSub) {
			textContent := string(af.Content)
			wf, aErr := s.upsertWorkspaceFileInTx(ctx, tx, projectID, cleanSub, textContent, execRes.ResolvedModel)
			if aErr != nil {
				return StepHarvestResult{}, aErr
			}
			savedArtifacts = append(savedArtifacts, SavedArtifactReceipt{
				RelPath:       af.RelPath,
				WorkspacePath: wf.Path,
				VersionID:     wf.VersionID,
				SHA256:        wf.SHA256,
				Size:          wf.Size,
			})
		} else {
			if err := s.saveBinaryObject(af.SHA256, af.Content); err != nil {
				return StepHarvestResult{}, err
			}
			savedArtifacts = append(savedArtifacts, SavedArtifactReceipt{
				RelPath: af.RelPath,
				SHA256:  af.SHA256,
				Size:    af.Size,
			})
		}
	}

	// (5) Auto-distill project-scoped lesson into research/lessons-learned.md when warm repair resolved a gate block (§4.5).
	lessonRecorded := false
	if execRes.RepairAttempts > 0 && len(firstIntercepted) > 0 {
		lessonEntry := formatProjectLessonEntry(spec, execRes.RepairAttempts, firstIntercepted, now)
		existingLessons := ""
		if curLessonWF, lErr := currentWorkspaceFile(ctx, tx, projectID, ProjectLessonsWorkspacePath); lErr == nil {
			if rawBytes, rErr := s.readObject(curLessonWF.SHA256); rErr == nil {
				existingLessons = string(rawBytes)
			}
		}
		var nextLessons string
		if strings.TrimSpace(existingLessons) == "" {
			nextLessons = "# 项目踩坑与门禁修复经验账本（Lessons Learned）\n\n" + lessonEntry
		} else {
			nextLessons = strings.TrimRight(existingLessons, "\n") + "\n\n" + lessonEntry
		}
		if _, err := s.upsertWorkspaceFileInTx(ctx, tx, projectID, ProjectLessonsWorkspacePath, nextLessons, ""); err != nil {
			return StepHarvestResult{}, err
		}
		lessonRecorded = true
	}

	// (6) Record immutable audit receipt in executor_runs.
	tier := spec.ComplexityTier
	if tier == "" {
		tier = executor.ComplexityStandard
	}
	adv := execRes.AdversarialStatus
	if adv == "" {
		adv = executor.AdversarialNotApplicable
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO executor_runs (
		run_id, project_id, task_id, role, complexity_tier, engine, profile_id, resolved_model,
		adversarial_status, peer_mcp_calls, session_id, num_turns, repair_attempts, verified_new_dois,
		input_tokens, cached_tokens, output_tokens, duration_ms, gate_status, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		execRes.RunID, projectID, spec.TaskID, string(spec.Role), tier,
		string(execRes.Engine), execRes.ProfileID, execRes.ResolvedModel, adv,
		execRes.PeerMCPCalls, execRes.SessionID, execRes.NumTurns, execRes.RepairAttempts, len(newDOIs),
		execRes.InputTokens, execRes.CachedTokens, execRes.OutputTokens, execRes.DurationMs, "passed", now); err != nil {
		return StepHarvestResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return StepHarvestResult{}, err
	}

	return StepHarvestResult{
		ExecResult:      execRes,
		DeliverableDoc:  WorkspaceDocument{WorkspaceFile: savedDeliverable, Content: deliverableContent},
		VerifiedNewDOIs: newDOIs,
		BlackboardSaved: bbSaved,
		LessonRecorded:  lessonRecorded,
		SavedArtifacts:  savedArtifacts,
	}, nil
}

func (s *Store) upsertWorkspaceFileInTx(
	ctx context.Context,
	tx *sql.Tx,
	projectID, wsPath, content, generatorModel string,
) (WorkspaceFile, error) {
	wsPath = path.Clean(strings.ReplaceAll(strings.TrimSpace(wsPath), "\\", "/"))
	file := workspaceTextFile(wsPath, content)
	latest, err := currentWorkspaceFile(ctx, tx, projectID, wsPath)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkspaceFile{}, err
	}
	if err == nil && latest.SHA256 == file.SHA256 {
		if strings.TrimSpace(generatorModel) != "" {
			_, _ = tx.ExecContext(ctx, `UPDATE workspace_versions SET generator_model = ?
				WHERE project_id = ? AND version_id = ?`, strings.TrimSpace(generatorModel), projectID, latest.VersionID)
		}
		return latest, nil
	}
	saved, err := s.insertWorkspaceVersion(ctx, tx, projectID, file, &content)
	if err != nil {
		return WorkspaceFile{}, err
	}
	if strings.TrimSpace(generatorModel) != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE workspace_versions SET generator_model = ?
			WHERE project_id = ? AND version_id = ?`, strings.TrimSpace(generatorModel), projectID, saved.VersionID); err != nil {
			return WorkspaceFile{}, err
		}
	}
	return saved, nil
}

func (s *Store) saveBinaryObject(digest string, data []byte) error {
	staged, err := os.CreateTemp(s.objectsDir, ".bin-")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	if _, err := staged.Write(data); err != nil {
		return err
	}
	return s.publishObject(staged, digest)
}

func (s *Store) effectiveAgentsRoot() string {
	s.executorMu.Lock()
	root := s.agentsRootDir
	s.executorMu.Unlock()
	if root != "" {
		return root
	}
	return discoverAgentsRoot()
}

func resolveHarvesterPython(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if envPy := strings.TrimSpace(os.Getenv("SCRIPT_RUN_TEST_PYTHON")); envPy != "" {
		if _, err := os.Stat(envPy); err == nil {
			return envPy
		}
	}
	for _, cand := range []string{"python3", "python"} {
		if found, err := exec.LookPath(cand); err == nil {
			return found
		}
	}
	return ""
}

type hostManuscriptAuditReport struct {
	Diagnostics []struct {
		Line     int    `json:"line"`
		Severity string `json:"severity"`
		Rule     string `json:"rule"`
		Message  string `json:"message"`
	} `json:"diagnostics"`
}

// runHostSealedManuscriptAudit executes the host's clean original `.agents/skills/manuscript-audit/scripts/check_manuscript.py`
// outside the CLI sandbox so an agent cannot bypass verification by tampering with sandbox scripts (§3.7, §5.3).
// When Python is absent on a bare user machine, it seamlessly falls back to Go-native deterministic validation.
func runHostSealedManuscriptAudit(
	ctx context.Context,
	pythonBin, agentsRoot, manuscriptMD, checkStage string,
	allowedCitationKeys []string,
	ledgerContent string,
	blackboard ManuscriptBlackboard,
) ([]string, error) {
	stage := strings.TrimSpace(checkStage)
	hostScript := ""
	if strings.TrimSpace(agentsRoot) != "" {
		candidate := filepath.Join(agentsRoot, "skills", "manuscript-audit", "scripts", "check_manuscript.py")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			hostScript = candidate
		}
	}

	if pythonBin != "" && hostScript != "" {
		tmpDir, err := os.MkdirTemp("", "provena-host-audit-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmpDir)

		msPath := filepath.Join(tmpDir, "deliverable.md")
		if err := os.WriteFile(msPath, []byte(manuscriptMD), 0o600); err != nil {
			return nil, err
		}

		effStage := stage
		if effStage == "" {
			effStage = "final"
		}
		scriptArgs := []string{hostScript, msPath, "--stage", effStage, "--no-auto-blackboard", "--json"}

		// Always enforce citation whitelist when allowedCitationKeys are provided or citations exist in prose.
		refsPath := filepath.Join(tmpDir, "verified_refs.txt")
		if err := os.WriteFile(refsPath, []byte(strings.Join(allowedCitationKeys, "\n")+"\n"), 0o600); err != nil {
			return nil, err
		}
		scriptArgs = append(scriptArgs, "--refs", refsPath)

		if strings.TrimSpace(ledgerContent) != "" {
			ledgerPath := filepath.Join(tmpDir, "claim-ledger.md")
			if err := os.WriteFile(ledgerPath, []byte(ledgerContent), 0o600); err == nil {
				scriptArgs = append(scriptArgs, "--ledger", ledgerPath)
			}
		}
		if !blackboard.IsEmpty() {
			bbPath := filepath.Join(tmpDir, "blackboard.json")
			if rawBB, mErr := json.Marshal(blackboard); mErr == nil {
				if os.WriteFile(bbPath, rawBB, 0o600) == nil {
					scriptArgs = append(scriptArgs, "--blackboard", bbPath)
				}
			}
		}

		auditCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(auditCtx, pythonBin, scriptArgs...)
		cmd.Dir = tmpDir
		cmd.Env = executor.BuildSubprocessEnv(executor.SubprocessEnvInput{
			ParentEnv:      os.Environ(),
			SandboxHomeDir: tmpDir,
			TempDir:        tmpDir,
			DisableNetwork: true,
		})
		outBytes, runErr := cmd.Output()
		var parsed hostManuscriptAuditReport
		if len(outBytes) > 0 && json.Unmarshal(outBytes, &parsed) == nil {
			var defects []string
			for _, d := range parsed.Diagnostics {
				if d.Severity != "error" {
					continue
				}
				// When CheckStage == "" (e.g. non-full-paper snippet step), skip full-manuscript section_missing errors
				// while still enforcing citation_missing, blackboard_*_drift, placeholder, and unproved_epistemic_verb!
				if stage == "" && d.Rule == "section_missing" {
					continue
				}
				defects = append(defects, fmt.Sprintf("L%d [%s]: %s", d.Line, d.Rule, d.Message))
			}
			return defects, nil
		}
		if runErr != nil && auditCtx.Err() != nil {
			return nil, auditCtx.Err()
		}
	}

	return checkManuscriptBlackboardAndVerbsGoFallback(manuscriptMD, stage, allowedCitationKeys, blackboard), nil
}

var (
	goEmpiricalProveEN = regexp.MustCompile(`(?i)\b(?:experiments?|ablations?|simulations?|empirical(?:\s+\w+)?|benchmarks?|results?|tables?|figures?|fig\.)\s+(?:[A-Za-z0-9.-]+\s+){0,2}?(?:clearly\s+|strongly\s+|further\s+|empirically\s+)?(?:prove|proves|proved)\b`)
	goEmpiricalProveZH = regexp.MustCompile(`(?:实验|消融|仿真|实证|数值结果|统计结果|对比结果|表\s*\d+|图\s*\d+)[^。；！？\n]{0,14}?(?:进一步|充分|有力|严格)?证明了?`)
)

func checkManuscriptBlackboardAndVerbsGoFallback(
	manuscriptMD, stage string,
	allowedKeys []string,
	bb ManuscriptBlackboard,
) []string {
	var defects []string
	allowed := make(map[string]bool, len(allowedKeys))
	for _, k := range allowedKeys {
		allowed[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(k), "@"))] = true
	}

	lockedTuples := make(map[string]string)
	for _, n := range bb.NotationTable {
		if tm := goTupleDefPattern.FindStringSubmatch(strings.Trim(n.Symbol, "$")); tm != nil && strings.Contains(tm[2], ",") {
			lockedTuples[compactMathExpr(tm[1])] = compactMathExpr(tm[2])
		}
	}
	seenTuples := make(map[string]string)

	lines := strings.Split(manuscriptMD, "\n")
	var fenceMarker byte
	var fenceLen int
	for idx, raw := range lines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(raw)
		if mk, ln, rest, ok := fenceLine(trimmed); ok {
			if fenceLen == 0 {
				fenceMarker, fenceLen = mk, ln
			} else if mk == fenceMarker && ln >= fenceLen && strings.TrimSpace(rest) == "" {
				fenceMarker, fenceLen = 0, 0
			}
			continue
		}
		if fenceLen != 0 {
			continue
		}

		for _, key := range extractCitationKeysFromLine(trimmed) {
			if !allowed[strings.ToLower(key)] {
				defects = append(defects, fmt.Sprintf("L%d [citation_missing]: 引用键「%s」未在已核验文献清单中登记。", lineNo, key))
			}
		}
		if stage != "plan" && !strings.HasPrefix(trimmed, ">") {
			if m := goEmpiricalProveEN.FindString(trimmed); m != "" {
				defects = append(defects, fmt.Sprintf("L%d [unproved_epistemic_verb]: 实证主语使用了虚高无证动词 %q。", lineNo, m))
			} else if m := goEmpiricalProveZH.FindString(trimmed); m != "" {
				defects = append(defects, fmt.Sprintf("L%d [unproved_epistemic_verb]: 实证主语使用了虚高无证动词 %q。", lineNo, m))
			}
		}
		for _, tm := range goTupleDefPattern.FindAllStringSubmatch(raw, -1) {
			if !strings.Contains(tm[2], ",") {
				continue
			}
			lhs := compactMathExpr(tm[1])
			rhs := compactMathExpr(tm[2])
			if want, ok := lockedTuples[lhs]; ok && rhs != want {
				defects = append(defects, fmt.Sprintf("L%d [blackboard_symbol_drift]: %s=(%s) 与全稿黑板锁定的 %s=(%s) 冲突。", lineNo, lhs, rhs, lhs, want))
			} else if first, seen := seenTuples[lhs]; seen && rhs != first {
				defects = append(defects, fmt.Sprintf("L%d [blackboard_symbol_drift]: %s=(%s) 与前文定义的 %s=(%s) 混用。", lineNo, lhs, rhs, lhs, first))
			} else {
				seenTuples[lhs] = rhs
			}
		}
		for _, lt := range bb.LockedTerms {
			for _, fa := range lt.ForbiddenAliases {
				if fa != "" && strings.Contains(raw, fa) {
					defects = append(defects, fmt.Sprintf("L%d [blackboard_term_drift]: 术语 %q 与黑板锁定术语 %q 不一致。", lineNo, fa, lt.Canonical))
				}
			}
		}
	}
	return defects
}

func collectAndValidateSandboxArtifacts(sbx *executor.Sandbox, requirePairedFigureSource bool) ([]executor.HarvestedFile, []string) {
	if sbx == nil {
		return nil, nil
	}
	artifactsDir := filepath.Join(sbx.OutDir, "artifacts")
	entries, err := os.ReadDir(artifactsDir)
	if err != nil || len(entries) == 0 {
		return nil, nil
	}

	var contracts []executor.OutputContract
	err = filepath.WalkDir(artifactsDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, rErr := filepath.Rel(sbx.WorkDir, p)
		if rErr == nil {
			contracts = append(contracts, executor.OutputContract{
				RelPath:  filepath.ToSlash(rel),
				Required: false,
				MaxBytes: 16 << 20,
			})
		}
		return nil
	})
	if err != nil || len(contracts) == 0 {
		return nil, nil
	}
	harvestedMap, hErr := sbx.HarvestOutputs(contracts, 16<<20)
	if hErr != nil {
		return nil, []string{hErr.Error()}
	}

	files := make([]executor.HarvestedFile, 0, len(harvestedMap))
	byRel := make(map[string]bool, len(harvestedMap))
	for rel, hf := range harvestedMap {
		byRel[strings.ToLower(rel)] = true
		files = append(files, hf)
	}
	slices.SortFunc(files, func(a, b executor.HarvestedFile) int {
		return strings.Compare(a.RelPath, b.RelPath)
	})

	var defects []string
	if requirePairedFigureSource {
		for _, hf := range files {
			lower := strings.ToLower(hf.RelPath)
			if !strings.HasSuffix(lower, ".png") && !strings.HasSuffix(lower, ".jpg") && !strings.HasSuffix(lower, ".jpeg") {
				continue
			}
			stem := lower[:strings.LastIndex(lower, ".")]
			hasEditable := byRel[stem+".svg"] || byRel[stem+".py"] || byRel[stem+".tex"]
			if !hasEditable {
				defects = append(defects, fmt.Sprintf("五步科研制图产物 %s 缺少同目录可编辑源码（须成对输出 .svg / .py / .tex）", hf.RelPath))
			}
		}
	}
	return files, defects
}

func collectCitingSentences(manuscriptText, citeKey, doi string) []string {
	if strings.TrimSpace(manuscriptText) == "" {
		return nil
	}
	wantKey := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(citeKey), "@"))
	wantDOI := strings.ToLower(strings.TrimSpace(doi))
	var out []string
	for _, rawLine := range strings.Split(manuscriptText, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		keys := extractCitationKeysFromLine(trimmed)
		matched := false
		for _, k := range keys {
			lk := strings.ToLower(k)
			if (wantKey != "" && lk == wantKey) || (wantDOI != "" && lk == wantDOI) {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, trimmed)
		}
	}
	return out
}

func rewriteCitationAliases(manuscript string, aliases map[string]string) string {
	if len(aliases) == 0 || manuscript == "" {
		return manuscript
	}
	out := manuscript
	for alias, canon := range aliases {
		out = strings.ReplaceAll(out, "@"+alias, "@"+canon)
		out = strings.ReplaceAll(out, "[cite:"+alias, "[cite:"+canon)
		out = strings.ReplaceAll(out, `\cite{`+alias+`}`, `\cite{`+canon+`}`)
	}
	return out
}

func ensureOptionalHarvestContracts(existing []executor.OutputContract) []executor.OutputContract {
	out := slices.Clone(existing)
	for _, optRel := range []string{"out/discovered-citations.json", "out/blackboard-patch.json"} {
		found := false
		for _, c := range out {
			if filepath.ToSlash(c.RelPath) == optRel {
				found = true
				break
			}
		}
		if !found {
			out = append(out, executor.OutputContract{RelPath: optRel, Required: false, MaxBytes: 2 << 20})
		}
	}
	return out
}

func primaryRequiredOutputRel(contracts []executor.OutputContract) string {
	for _, c := range contracts {
		if c.Required {
			return filepath.ToSlash(c.RelPath)
		}
	}
	return "out/deliverable.md"
}

func hasWorkspaceSnapshotPath(files []executor.VersionedFile, target string) bool {
	for _, f := range files {
		if path.Clean(strings.ReplaceAll(f.Path, "\\", "/")) == target {
			return true
		}
	}
	return false
}

func isTextWorkspaceArtifact(rel string) bool {
	lower := strings.ToLower(rel)
	for _, ext := range []string{".py", ".svg", ".tex", ".csv", ".tsv", ".md", ".json", ".txt", ".sh"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func formatProjectLessonEntry(spec executor.TaskSpec, repairs int, defects []string, ts string) string {
	var idBytes [4]byte
	_, _ = rand.Read(idBytes[:])
	lessonID := "lesson-" + hex.EncodeToString(idBytes[:])

	summary := strings.Join(defects, "；")
	if len(summary) > 360 {
		summary = summary[:360] + "..."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## [%s] %s · %s\n", lessonID, ts, firstNonEmpty(spec.TaskID, spec.RunID))
	fmt.Fprintf(&b, "- **触发角色**: `%s`（经历 %d 次 `--resume` 热修补通过）\n", spec.Role, repairs)
	fmt.Fprintf(&b, "- **拦截缺陷**: %s\n", summary)
	fmt.Fprintf(&b, "- **避坑规则**: 后续步骤动笔与交付前须预先核验上述约束，运行封印脚本确认 0 错误后再收尾。\n")
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

type PromoteLessonInput struct {
	LessonID    string `json:"lessonId,omitempty"`
	TargetSkill string `json:"targetSkill"`
	RuleSummary string `json:"ruleSummary"`
}

type PromoteLessonReceipt struct {
	ProjectID   string `json:"projectId"`
	LessonID    string `json:"lessonId,omitempty"`
	TargetSkill string `json:"targetSkill"`
	SkillFile   string `json:"skillFile"`
	PromotedAt  string `json:"promotedAt"`
}

// PromoteProjectLessonToGlobalSkill promotes a researcher-approved lesson from `research/lessons-learned.md`
// into `.agents/skills/<targetSkill>/SKILL.md` (§4.5, Appendix A). Global skills are NEVER mutated automatically
// without an explicit human confirmation request through this endpoint.
func (s *Store) PromoteProjectLessonToGlobalSkill(ctx context.Context, projectID string, in PromoteLessonInput) (PromoteLessonReceipt, error) {
	if _, err := s.getProject(ctx, projectID); err != nil {
		return PromoteLessonReceipt{}, err
	}
	skill := strings.TrimSpace(in.TargetSkill)
	if skill == "" || strings.ContainsAny(skill, `/\:*?"<>|`) || strings.Contains(skill, "..") {
		return PromoteLessonReceipt{}, errors.New("无效的目标 Skill 名称")
	}

	ruleText := strings.TrimSpace(in.RuleSummary)
	lessonID := strings.TrimSpace(in.LessonID)

	// Verify project has research/lessons-learned.md (and extract matching lesson if ruleSummary was omitted).
	wf, err := s.workspaceFile(ctx, projectID, ProjectLessonsWorkspacePath)
	if errors.Is(err, sql.ErrNoRows) {
		return PromoteLessonReceipt{}, errors.New("当前项目尚无 lessons-learned.md 踩坑经验记录")
	}
	if err != nil {
		return PromoteLessonReceipt{}, err
	}
	lessonsDoc, err := s.readWorkspaceDocument(wf)
	if err != nil {
		return PromoteLessonReceipt{}, err
	}
	if lessonID != "" && !strings.Contains(lessonsDoc.Content, "["+lessonID+"]") {
		return PromoteLessonReceipt{}, fmt.Errorf("未在 %s 中找到经验条目 %s", ProjectLessonsWorkspacePath, lessonID)
	}
	if ruleText == "" && lessonID != "" {
		ruleText = extractLessonSummaryByID(lessonsDoc.Content, lessonID)
	}
	if ruleText == "" {
		return PromoteLessonReceipt{}, errors.New("请提供经人工审核确认的经验规则摘要（ruleSummary）")
	}
	if len(ruleText) > 1024 {
		return PromoteLessonReceipt{}, errors.New("单条晋升经验摘要不得超过 1024 字节")
	}

	agentsRoot := s.effectiveAgentsRoot()
	if strings.TrimSpace(agentsRoot) == "" {
		return PromoteLessonReceipt{}, errors.New("未找到全局 .agents 目录")
	}
	skillMDPath := filepath.Join(agentsRoot, "skills", skill, "SKILL.md")
	rawSkill, err := os.ReadFile(skillMDPath)
	if err != nil {
		return PromoteLessonReceipt{}, fmt.Errorf("目标全局 Skill 不存在: %s", skill)
	}

	cleanBullet := "- " + strings.ReplaceAll(strings.TrimPrefix(ruleText, "- "), "\n", " ")
	if lessonID != "" {
		cleanBullet = fmt.Sprintf("- **[%s]** %s", lessonID, strings.ReplaceAll(strings.TrimPrefix(ruleText, "- "), "\n", " "))
	}

	skillContent := string(rawSkill)
	if !strings.Contains(skillContent, cleanBullet) {
		const sectionHeader = "## 实战避坑经验（Promoted Lessons）"
		if strings.Contains(skillContent, sectionHeader) {
			skillContent = strings.TrimRight(skillContent, "\n") + "\n" + cleanBullet + "\n"
		} else {
			skillContent = strings.TrimRight(skillContent, "\n") + "\n\n" + sectionHeader + "\n" + cleanBullet + "\n"
		}
		if err := os.WriteFile(skillMDPath, []byte(skillContent), 0o600); err != nil {
			return PromoteLessonReceipt{}, err
		}
	}

	now := time.Now().UTC().Format(createdAtLayout)
	return PromoteLessonReceipt{
		ProjectID:   projectID,
		LessonID:    lessonID,
		TargetSkill: skill,
		SkillFile:   path.Join(".agents", "skills", skill, "SKILL.md"),
		PromotedAt:  now,
	}, nil
}

func extractLessonSummaryByID(markdown, lessonID string) string {
	marker := "[" + lessonID + "]"
	idx := strings.Index(markdown, marker)
	if idx < 0 {
		return ""
	}
	block := markdown[idx:]
	if nextHdr := strings.Index(block[len(marker):], "\n## "); nextHdr >= 0 {
		block = block[:len(marker)+nextHdr]
	}
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(trimmed, "- **拦截缺陷**:"); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
