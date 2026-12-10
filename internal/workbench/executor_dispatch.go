package workbench

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"research-agent/internal/executor"
	"research-agent/internal/inference"
	"research-agent/internal/literature"
)

type execScopeContextKey struct{}

type taskExecScope struct {
	store                 *Store
	project               Project
	taskID                string
	role                  executor.Role
	stepKey               string
	language              string
	forbidModelID         string
	waiveAdversarial      bool
	beforeRevisionMD      string
	revisionTickets       []executor.RevisionTicket
	lastResolvedModel     string
	lastAdversarialStatus string
	repairExhausted       atomic.Bool
	subCallSeq            atomic.Int32
}

func withTaskExecScope(ctx context.Context, scope *taskExecScope) context.Context {
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, execScopeContextKey{}, scope)
}

func execScopeFromContext(ctx context.Context) *taskExecScope {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(execScopeContextKey{}).(*taskExecScope)
	return sc
}

func (s *Store) hasStoredExecutorRouting(ctx context.Context, projectID string) bool {
	if s == nil {
		return false
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_routing WHERE project_id IN ('', ?))`,
		strings.TrimSpace(projectID)).Scan(&exists)
	return err == nil && exists
}

func isExplicitlyBoundRole(bindings []ExecutorRoleBinding, target ExecutorRoleBinding) bool {
	if !target.Configured {
		return false
	}
	switch target.InheritedFrom {
	case "global", "project":
		return true
	case string(executor.RoleWorkflowExecute):
		for _, wf := range bindings {
			if wf.Role == executor.RoleWorkflowExecute {
				return wf.Configured && (wf.InheritedFrom == "global" || wf.InheritedFrom == "project")
			}
		}
	}
	return false
}

// IsExecutorRoleConfigured reports whether the CC-Switch / CLI routing table has an explicitly bound
// and authenticated profile for `role` on `projectID`. In legacy unit tests that only inject `*inference.Client`
// without saving `executor_routing`, this deterministically returns false even if the host has `~/.codex/auth.json`.
func (s *Store) IsExecutorRoleConfigured(ctx context.Context, projectID string, role executor.Role) bool {
	if !s.hasStoredExecutorRouting(ctx, projectID) {
		return false
	}
	bindings, err := s.ListExecutorRouting(ctx, projectID)
	if err != nil {
		return false
	}
	for _, b := range bindings {
		if b.Role == role {
			return isExplicitlyBoundRole(bindings, b)
		}
	}
	return false
}

func (s *Store) AnyExecutorConfigured(ctx context.Context, projectID string) bool {
	if !s.hasStoredExecutorRouting(ctx, projectID) {
		return false
	}
	bindings, err := s.ListExecutorRouting(ctx, projectID)
	if err != nil {
		return false
	}
	for _, b := range bindings {
		if isExplicitlyBoundRole(bindings, b) {
			return true
		}
	}
	return false
}

func (s *Store) ExecutorRoleModelInfo(ctx context.Context, projectID string, role executor.Role) (modelName, engineName string) {
	if !s.hasStoredExecutorRouting(ctx, projectID) {
		return "", ""
	}
	bindings, err := s.ListExecutorRouting(ctx, projectID)
	if err != nil {
		return "", ""
	}
	for _, b := range bindings {
		if b.Role == role && isExplicitlyBoundRole(bindings, b) {
			return b.ResolvedModel, string(b.Engine)
		}
	}
	return "", ""
}

var waiverRegistry struct {
	mu    sync.Mutex
	items map[string]bool
}

func waiverKey(projectID, targetID string) string {
	return strings.TrimSpace(projectID) + "/" + strings.TrimSpace(targetID)
}

func (s *Store) SetReviewAdversarialWaiver(projectID, targetID string, waive bool) {
	waiverRegistry.mu.Lock()
	defer waiverRegistry.mu.Unlock()
	if waiverRegistry.items == nil {
		waiverRegistry.items = make(map[string]bool)
	}
	if waive {
		waiverRegistry.items[waiverKey(projectID, targetID)] = true
	} else {
		delete(waiverRegistry.items, waiverKey(projectID, targetID))
	}
}

func (s *Store) HasReviewAdversarialWaiver(projectID, targetID string) bool {
	waiverRegistry.mu.Lock()
	defer waiverRegistry.mu.Unlock()
	return waiverRegistry.items[waiverKey(projectID, targetID)]
}

func inferComplexityTierForStep(stepKey string) string {
	lower := strings.ToLower(strings.TrimSpace(stepKey))
	for _, heavy := range []string{"solve", "model", "simulation", "proof", "derive", "theorem", "monte_carlo", "dynamics"} {
		if strings.Contains(lower, heavy) {
			return executor.ComplexityDeep
		}
	}
	return executor.ComplexityStandard
}

func (s *Store) collectSandboxWorkspaceAndMaterials(
	ctx context.Context,
	projectID string,
	maskTablePII bool,
) (wsFiles []executor.VersionedFile, matMounts []executor.MaterialMount, tempStagedDir string, hasNetworkFiles bool) {
	files, err := s.listWorkspaceFiles(ctx, projectID, "", "", "", 0, 40)
	if err == nil {
		for _, wf := range files {
			if strings.HasPrefix(wf.Path, "research/network-") {
				hasNetworkFiles = true
			}
			if wf.Size > 2<<20 {
				continue
			}
			if doc, rErr := s.readWorkspaceDocument(wf); rErr == nil {
				wsFiles = append(wsFiles, executor.VersionedFile{
					Path:      wf.Path,
					VersionID: wf.VersionID,
					SHA256:    wf.SHA256,
					Content:   []byte(doc.Content),
				})
			}
		}
	}

	materials, mErr := s.listMaterials(ctx, projectID, "", 0, 32)
	if mErr == nil && len(materials) > 0 {
		for _, mat := range materials {
			objPath := filepath.Join(s.objectsDir, mat.SHA256)
			if _, statErr := os.Stat(objPath); statErr != nil {
				continue
			}
			mountName := sanitizeRelativeMaterialName(mat.Name, mat.MaterialID)
			srcPath := objPath

			// §5.3 Default PII masking on structured CSV/TSV tables mounted into networked CLI sandboxes.
			if maskTablePII && isTableMaterialName(mat.Name) && mat.Size <= 4<<20 {
				if raw, rErr := os.ReadFile(objPath); rErr == nil && utf8.Valid(raw) {
					if masked, count := maskPIIText(string(raw)); count > 0 {
						if tempStagedDir == "" {
							tempStagedDir, _ = os.MkdirTemp("", "provena-pii-stage-*")
						}
						if tempStagedDir != "" {
							stagedFile := filepath.Join(tempStagedDir, filepath.Base(mountName))
							if os.WriteFile(stagedFile, []byte(masked), 0o444) == nil {
								srcPath = stagedFile
							}
						}
					}
				}
			}

			matMounts = append(matMounts, executor.MaterialMount{
				Name:       mountName,
				ObjectPath: srcPath,
				SHA256:     mat.SHA256,
			})
		}
	}
	return wsFiles, matMounts, tempStagedDir, hasNetworkFiles
}

func sanitizeRelativeMaterialName(name, fallbackID string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 0x20 {
			return '_'
		}
		return r
	}, base)
	if base == "" || base == "." || base == ".." {
		return "material_" + fallbackID
	}
	return base
}

func (s *Store) dispatchScopedExecutorTask(
	ctx context.Context,
	scope *taskExecScope,
	systemPrompt, userInput string,
	maxTokens, outputLimit int,
) (string, error) {
	rt, err := s.ExecutorRuntime()
	if err != nil {
		return "", err
	}
	projectID := scope.project.ProjectID
	seq := int(scope.subCallSeq.Add(1))
	runID := scope.taskID
	if runID == "" {
		runID = "exec_adhoc"
	}
	if seq > 1 {
		runID = fmt.Sprintf("%s_part%d", runID, seq)
	}

	sandboxPolicy := executor.SandboxWorkspaceWrite
	switch scope.role {
	case executor.RoleBlindReview, executor.RoleConversation:
		sandboxPolicy = executor.SandboxReadOnly
	case executor.RoleSelectionEdit, executor.RoleMultimodal:
		sandboxPolicy = executor.SandboxNoTools
	}

	_, engineName := s.ExecutorRoleModelInfo(ctx, projectID, scope.role)
	if seq == 1 {
		s.BeginTaskTrace(projectID, scope.taskID, engineName, string(scope.role))
	}

	wsFiles, matMounts, stagedPIIDir, hasNetFiles := s.collectSandboxWorkspaceAndMaterials(ctx, projectID, true)
	if stagedPIIDir != "" {
		defer os.RemoveAll(stagedPIIDir)
	}

	existingBB, _, _ := s.LoadProjectBlackboard(ctx, projectID)
	var bbBytes []byte
	if !existingBB.IsEmpty() {
		bbBytes, _ = json.MarshalIndent(existingBB, "", "  ")
	}

	existingCitations, _ := s.listCitations(ctx, projectID, 0, 300)
	var verifiedBytes []byte
	if len(existingCitations) > 0 {
		type vItem struct {
			CiteKey  string `json:"citeKey"`
			DOI      string `json:"doi"`
			Title    string `json:"title,omitempty"`
			Abstract string `json:"abstract,omitempty"`
		}
		vList := make([]vItem, 0, len(existingCitations))
		for _, c := range existingCitations {
			vList = append(vList, vItem{CiteKey: citationKey(c.DOI), DOI: c.DOI, Title: c.Title, Abstract: c.Abstract})
		}
		verifiedBytes, _ = json.MarshalIndent(vList, "", "  ")
	}

	lang := scope.language
	if lang == "" {
		lang = "zh-CN"
	}
	skills := s.filterAvailableAgentSkills(SkillsForWorkflowTask(scope.project.TemplateID, scope.stepKey, hasNetFiles))
	if sandboxPolicy == executor.SandboxNoTools {
		skills = nil
	}

	enablePeerMCP := scope.role == executor.RoleWorkflowExecute &&
		sandboxPolicy == executor.SandboxWorkspaceWrite &&
		s.IsExecutorRoleConfigured(ctx, projectID, executor.RoleBlindReview)

	var (
		gateMu          sync.Mutex
		verifiedNewDOIs []literature.VerifiedWork
		mergedBB        = existingBB
		bbChanged       bool
		firstDefects    []string
	)
	verifier := literature.NewQuorumVerifier(literature.QuorumConfig{})

	spec := executor.TaskSpec{
		RunID:               runID,
		ProjectID:           projectID,
		TaskID:              scope.taskID,
		Language:            lang,
		Role:                scope.role,
		ComplexityTier:      inferComplexityTierForStep(scope.stepKey),
		ForbidModelID:       scope.forbidModelID,
		WaiveAdversarial:    scope.waiveAdversarial,
		AllowWebSearch:      sandboxPolicy != executor.SandboxNoTools,
		EnablePeerMCP:       enablePeerMCP,
		Skills:              skills,
		SystemContract:      strings.TrimSpace(systemPrompt),
		UserPrompt:          userInput,
		BlackboardJSON:      bbBytes,
		VerifiedSourcesJSON: verifiedBytes,
		RevisionTickets:     scope.revisionTickets,
		WorkspaceFiles:      wsFiles,
		ReadOnlyMaterials:   matMounts,
		Sandbox:             sandboxPolicy,
		MaxOutputBytes:      max(outputLimit, planMaxSize),
		MaxOutputTokens:     maxTokens,
		ExpectedOutputs: ensureOptionalHarvestContracts([]executor.OutputContract{
			{RelPath: "out/deliverable.md", Required: true, MaxBytes: max(outputLimit, planMaxSize)},
		}),
		BeforeDispatch: func(dCtx context.Context) error {
			return s.recordModelDispatch(dCtx, projectID, scope.taskID, "")
		},
		GateValidator: func(gCtx context.Context, sbx *executor.Sandbox, outputs map[string]executor.HarvestedFile) ([]string, error) {
			var defects []string
			outText := string(outputs["out/deliverable.md"].Content)

			// 1. Validate FAROS RevisionTickets anti-fabrication rule on revision steps!
			if scope.role == executor.RoleRevision && scope.beforeRevisionMD != "" {
				hasArtifactEvidence := sandboxHasComputationArtifact(sbx)
				candidateAfter := resolveRevisedTextForTicketGate(scope.beforeRevisionMD, outText)
				revDefects := ValidateRevisionAgainstTickets(scope.beforeRevisionMD, candidateAfter, scope.revisionTickets, hasArtifactEvidence)
				defects = append(defects, revDefects...)
			}

			// 2. Validate optional out/blackboard-patch.json.
			localBB := existingBB
			localBBChanged := false
			if patchF, ok := outputs["out/blackboard-patch.json"]; ok && len(bytes.TrimSpace(patchF.Content)) > 0 {
				var patch ManuscriptBlackboard
				if err := json.Unmarshal(patchF.Content, &patch); err != nil {
					defects = append(defects, "out/blackboard-patch.json JSON 解析失败: "+err.Error())
				} else {
					m, conflicts := MergeBlackboardPatch(existingBB, patch)
					if len(conflicts) > 0 {
						defects = append(defects, conflicts...)
					} else {
						localBB = m
						localBBChanged = !patch.IsEmpty()
					}
				}
			}

			// 3. Validate optional out/discovered-citations.json via 3-library 2/3 quorum + abstract-claim alignment.
			var localNewWorks []literature.VerifiedWork
			if discF, ok := outputs["out/discovered-citations.json"]; ok && len(bytes.TrimSpace(discF.Content)) > 0 {
				var cands []literature.CandidateCitation
				if err := json.Unmarshal(discF.Content, &cands); err != nil {
					defects = append(defects, "out/discovered-citations.json JSON 解析失败: "+err.Error())
				} else {
					for i, cand := range cands {
						cand.ClaimLines = collectCitingSentences(outText, cand.CiteKey, cand.DOI)
						vw, vErr := verifier.VerifyCandidate(gCtx, cand)
						if vErr != nil {
							defects = append(defects, fmt.Sprintf("新发现文献 #%d 未通过三库 2/3 交叉验真或摘要对齐: %v", i+1, vErr))
							continue
						}
						localNewWorks = append(localNewWorks, vw)
					}
				}
			}

			gateMu.Lock()
			if len(defects) > 0 && len(firstDefects) == 0 {
				firstDefects = slices.Clone(defects)
			}
			if len(defects) == 0 {
				verifiedNewDOIs = localNewWorks
				mergedBB = localBB
				bbChanged = localBBChanged
			}
			gateMu.Unlock()
			return defects, nil
		},
	}

	res, err := rt.Run(ctx, spec, func(ev executor.ExecEvent) {
		s.AppendTaskTrace(projectID, scope.taskID, ev)
	})
	if errors.Is(err, executor.ErrGateValidationFailed) {
		scope.repairExhausted.Store(true)
	}
	if err != nil {
		return "", err
	}

	scope.lastResolvedModel = res.ResolvedModel
	scope.lastAdversarialStatus = res.AdversarialStatus

	output := string(res.Outputs["out/deliverable.md"].Content)
	if strings.TrimSpace(output) == "" {
		output = res.FinalText
	}
	if strings.TrimSpace(output) == "" {
		return "", errors.New("executor returned empty deliverable")
	}
	output = unwrapExecutorJSONFenceIfApplicable(systemPrompt, output)

	// Persist sidecar harvest outputs (verified citations, blackboard patch, lessons-learned, audit receipt).
	for _, vw := range verifiedNewDOIs {
		_, _, _ = s.saveCitation(ctx, projectID, vw.Work)
	}
	if bbChanged {
		_, _ = s.SaveProjectBlackboard(ctx, projectID, mergedBB)
	}
	if res.RepairAttempts > 0 && len(firstDefects) > 0 {
		s.appendProjectLessonBestEffort(ctx, projectID, spec, res.RepairAttempts, firstDefects)
	}
	_ = s.RecordExecutorRun(ctx, ExecutorRunReceipt{
		RunID:             res.RunID,
		ProjectID:         projectID,
		TaskID:            scope.taskID,
		Role:              scope.role,
		ComplexityTier:    spec.ComplexityTier,
		Engine:            res.Engine,
		ProfileID:         res.ProfileID,
		ResolvedModel:     res.ResolvedModel,
		AdversarialStatus: res.AdversarialStatus,
		PeerMCPCalls:      res.PeerMCPCalls,
		SessionID:         res.SessionID,
		NumTurns:          res.NumTurns,
		RepairAttempts:    res.RepairAttempts,
		VerifiedNewDOIs:   len(verifiedNewDOIs),
		InputTokens:       res.InputTokens,
		CachedTokens:      res.CachedTokens,
		OutputTokens:      res.OutputTokens,
		DurationMs:        res.DurationMs,
		GateStatus:        "passed",
	})

	return output, nil
}

func sandboxHasComputationArtifact(sbx *executor.Sandbox) bool {
	if sbx == nil {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(sbx.OutDir, "artifacts"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		for _, ext := range []string{".py", ".csv", ".tsv", ".json", ".log"} {
			if strings.HasSuffix(lower, ext) {
				return true
			}
		}
	}
	return false
}

// resolveRevisedTextForTicketGate handles both full-markdown revisions and line-edit JSON revisions
// (`{"edits":[{"line":N,"replacement":"..."}]}`) used by automatic_revision.md.
func resolveRevisedTextForTicketGate(beforeMD, rawOutput string) string {
	trimmed := strings.TrimSpace(rawOutput)
	if !strings.HasPrefix(trimmed, "{") {
		return rawOutput
	}
	var parsed struct {
		Edits []struct {
			Line        int     `json:"line"`
			Replacement *string `json:"replacement"`
		} `json:"edits"`
	}
	if json.Unmarshal([]byte(trimmed), &parsed) != nil || len(parsed.Edits) == 0 {
		return rawOutput
	}
	lines := strings.Split(beforeMD, "\n")
	for _, ed := range parsed.Edits {
		if ed.Line >= 1 && ed.Line <= len(lines) && ed.Replacement != nil {
			lines[ed.Line-1] = *ed.Replacement
		}
	}
	return strings.Join(lines, "\n")
}

func (s *Store) appendProjectLessonBestEffort(ctx context.Context, projectID string, spec executor.TaskSpec, repairs int, defects []string) {
	entry := formatProjectLessonEntry(spec, repairs, defects, "")
	baseSHA := ""
	existing := ""
	if wf, err := s.workspaceFile(ctx, projectID, ProjectLessonsWorkspacePath); err == nil {
		baseSHA = wf.SHA256
		if doc, rErr := s.readWorkspaceDocument(wf); rErr == nil {
			existing = doc.Content
		}
	}
	var next string
	if strings.TrimSpace(existing) == "" {
		next = "# 项目踩坑与门禁修复经验账本（Lessons Learned）\n\n" + entry
	} else {
		next = strings.TrimRight(existing, "\n") + "\n\n" + entry
	}
	_, _ = s.saveWorkspaceDocument(ctx, projectID, ProjectLessonsWorkspacePath, baseSHA, next)
}

const copilotProposalFencePrefix = "<<<PROVENA_TASK_PROPOSAL_JSON"
const copilotProposalFenceSuffix = "PROVENA_TASK_PROPOSAL_JSON>>>"

// generateCopilotTurnViaExecutor runs the right-hand AI Copilot inside a read-only CLI sandbox
// (`RoleConversation` + `SandboxReadOnly`, §4.3 & §7), granting cross-project Read/Grep/Glob and web search
// while preventing any direct modification of formal workspace files.
func (s *Store) generateCopilotTurnViaExecutor(
	ctx context.Context,
	project Project,
	turn Turn,
	messages []inference.Message,
	tool *inference.Tool,
	emit func(string) error,
) (json.RawMessage, int, error) {
	rt, err := s.ExecutorRuntime()
	if err != nil {
		return nil, 0, err
	}

	var sysBuilder, promptBuilder strings.Builder
	for _, m := range messages {
		if m.Role == "system" {
			sysBuilder.WriteString(m.Content)
			sysBuilder.WriteString("\n\n")
		} else {
			fmt.Fprintf(&promptBuilder, "[%s]\n%s\n\n", strings.ToUpper(m.Role), m.Content)
		}
	}
	sysBuilder.WriteString("You are running inside Provena's read-only Copilot sandbox (`workspace/` contains project files, `materials/` contains uploaded materials). Inspect files directly with Read/Grep/Glob when needed; never attempt to modify workspace files.\n")
	if tool != nil {
		fmt.Fprintf(&sysBuilder, "\nWhen the user's request warrants proposing a structured research task, workflow run, manuscript check, or selection edit according to tool `%s` (%s, JSON schema: %s), emit your concise explanation first (optional) and place the exact tool JSON arguments inside:\n%s\n{...}\n%s\n",
			tool.Name, tool.Description, string(tool.Parameters), copilotProposalFencePrefix, copilotProposalFenceSuffix)
	}

	wsFiles, matMounts, stagedDir, _ := s.collectSandboxWorkspaceAndMaterials(ctx, project.ProjectID, true)
	if stagedDir != "" {
		defer os.RemoveAll(stagedDir)
	}

	_, engineName := s.ExecutorRoleModelInfo(ctx, project.ProjectID, executor.RoleConversation)
	s.BeginTaskTrace(project.ProjectID, turn.TurnID, engineName, string(executor.RoleConversation))
	defer s.EndTaskTrace(project.ProjectID, turn.TurnID)

	res, err := rt.Run(ctx, executor.TaskSpec{
		RunID:             turn.TurnID,
		ProjectID:         project.ProjectID,
		TaskID:            turn.TurnID,
		Language:          "zh-CN",
		Role:              executor.RoleConversation,
		Sandbox:           executor.SandboxReadOnly,
		AllowWebSearch:    true,
		DisableWarmRepair: true,
		SystemContract:    sysBuilder.String(),
		UserPrompt:        promptBuilder.String(),
		WorkspaceFiles:    wsFiles,
		ReadOnlyMaterials: matMounts,
		MaxOutputBytes:    maxTurnOutputBytes,
		BeforeDispatch: func(dCtx context.Context) error {
			return s.recordModelDispatch(dCtx, project.ProjectID, "", turn.TurnID)
		},
	}, func(ev executor.ExecEvent) {
		s.AppendTaskTrace(project.ProjectID, turn.TurnID, ev)
	})
	if err != nil {
		return nil, 0, err
	}

	_ = s.RecordExecutorRun(ctx, ExecutorRunReceipt{
		RunID:         res.RunID,
		ProjectID:     project.ProjectID,
		TaskID:        turn.TurnID,
		Role:          executor.RoleConversation,
		Engine:        res.Engine,
		ProfileID:     res.ProfileID,
		ResolvedModel: res.ResolvedModel,
		SessionID:     res.SessionID,
		NumTurns:      res.NumTurns,
		InputTokens:   res.InputTokens,
		CachedTokens:  res.CachedTokens,
		OutputTokens:  res.OutputTokens,
		DurationMs:    res.DurationMs,
		GateStatus:    "passed",
	})

	publicText, rawArgs := splitCopilotReplyAndProposal(res.FinalText, tool != nil)
	bytesWritten := 0
	if publicText != "" {
		if emitErr := emit(publicText); emitErr != nil {
			return nil, bytesWritten, emitErr
		}
		bytesWritten += len(publicText)
	}
	return rawArgs, bytesWritten, nil
}

func splitCopilotReplyAndProposal(fullText string, allowProposal bool) (cleanText string, proposalArgs json.RawMessage) {
	if !allowProposal {
		return strings.TrimSpace(fullText), nil
	}
	startIdx := strings.Index(fullText, copilotProposalFencePrefix)
	endIdx := strings.Index(fullText, copilotProposalFenceSuffix)
	if startIdx >= 0 && endIdx > startIdx {
		rawBlock := strings.TrimSpace(fullText[startIdx+len(copilotProposalFencePrefix) : endIdx])
		rawBlock = strings.TrimPrefix(rawBlock, "```json")
		rawBlock = strings.TrimPrefix(rawBlock, "```")
		rawBlock = strings.TrimSuffix(rawBlock, "```")
		rawBlock = strings.TrimSpace(rawBlock)
		if json.Valid([]byte(rawBlock)) && strings.HasPrefix(rawBlock, "{") {
			visible := strings.TrimSpace(fullText[:startIdx] + "\n" + fullText[endIdx+len(copilotProposalFenceSuffix):])
			return visible, json.RawMessage(rawBlock)
		}
	}
	return strings.TrimSpace(fullText), nil
}

func (s *Store) filterAvailableAgentSkills(candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	s.executorMu.Lock()
	root := strings.TrimSpace(s.agentsRootDir)
	s.executorMu.Unlock()
	if root == "" {
		root = ".agents"
	}
	var out []string
	for _, name := range candidates {
		info, err := os.Stat(filepath.Join(root, "skills", name))
		if err == nil && info.IsDir() {
			out = append(out, name)
		}
	}
	return out
}

func unwrapExecutorJSONFenceIfApplicable(systemPrompt, output string) string {
	trimmed := strings.TrimSpace(output)
	if !strings.HasPrefix(trimmed, "```") {
		return output
	}
	lowerPrompt := strings.ToLower(systemPrompt)
	if !strings.Contains(lowerPrompt, "json") {
		return output
	}
	inner := strings.TrimPrefix(trimmed, "```json")
	inner = strings.TrimPrefix(inner, "```JSON")
	inner = strings.TrimPrefix(inner, "```")
	if idx := strings.LastIndex(inner, "```"); idx >= 0 {
		candidate := strings.TrimSpace(inner[:idx])
		if json.Valid([]byte(candidate)) {
			return candidate
		}
	}
	return output
}

func lookupExecutorRunModelQuery(ctx context.Context, db workspaceQuery, projectID, taskID string) string {
	if strings.TrimSpace(taskID) == "" {
		return ""
	}
	var resolved string
	err := db.QueryRowContext(ctx, `SELECT resolved_model FROM executor_runs
		WHERE project_id = ? AND task_id = ? AND resolved_model <> ''
		ORDER BY created_at DESC LIMIT 1`, projectID, taskID).Scan(&resolved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	return strings.TrimSpace(resolved)
}

func (s *Store) runImageReviewViaExecutor(ctx context.Context, projectID, taskID, format string, imageBody []byte) (string, error) {
	rt, err := s.ExecutorRuntime()
	if err != nil {
		return "", err
	}
	_, engineName := s.ExecutorRoleModelInfo(ctx, projectID, executor.RoleMultimodal)
	s.BeginTaskTrace(projectID, taskID, engineName, string(executor.RoleMultimodal))
	defer s.EndTaskTrace(projectID, taskID)

	res, err := rt.Run(ctx, executor.TaskSpec{
		RunID:             taskID,
		ProjectID:         projectID,
		TaskID:            taskID,
		Role:              executor.RoleMultimodal,
		Sandbox:           executor.SandboxNoTools,
		DisableWarmRepair: true,
		UserPrompt:        imageReviewPrompt,
		Image:             &executor.ImageInput{Format: format, Data: imageBody},
		MaxOutputTokens:   2048,
		MaxOutputBytes:    maxImageReviewResponse,
		ExpectedOutputs: []executor.OutputContract{
			{RelPath: "out/deliverable.md", Required: true, MaxBytes: maxImageReviewResponse},
		},
		BeforeDispatch: func(dCtx context.Context) error {
			return s.recordModelDispatch(dCtx, projectID, taskID, "")
		},
	}, func(ev executor.ExecEvent) {
		s.AppendTaskTrace(projectID, taskID, ev)
	})
	if err != nil {
		return "", err
	}
	_ = s.RecordExecutorRun(ctx, ExecutorRunReceipt{
		RunID:         res.RunID,
		ProjectID:     projectID,
		TaskID:        taskID,
		Role:          executor.RoleMultimodal,
		Engine:        res.Engine,
		ProfileID:     res.ProfileID,
		ResolvedModel: res.ResolvedModel,
		InputTokens:   res.InputTokens,
		OutputTokens:  res.OutputTokens,
		DurationMs:    res.DurationMs,
		GateStatus:    "passed",
	})
	out := string(res.Outputs["out/deliverable.md"].Content)
	if strings.TrimSpace(out) == "" {
		out = res.FinalText
	}
	return unwrapExecutorJSONFenceIfApplicable("json", out), nil
}

func (s *Store) runImageGenerationViaExecutor(ctx context.Context, projectID, taskID, prompt, size, quality string) ([]byte, error) {
	rt, err := s.ExecutorRuntime()
	if err != nil {
		return nil, err
	}
	_, engineName := s.ExecutorRoleModelInfo(ctx, projectID, executor.RoleMultimodal)
	s.BeginTaskTrace(projectID, taskID, engineName, string(executor.RoleMultimodal))
	defer s.EndTaskTrace(projectID, taskID)

	res, err := rt.Run(ctx, executor.TaskSpec{
		RunID:             taskID,
		ProjectID:         projectID,
		TaskID:            taskID,
		Role:              executor.RoleMultimodal,
		Sandbox:           executor.SandboxNoTools,
		DisableWarmRepair: true,
		ImageGen: &executor.ImageGenSpec{
			Prompt:  prompt,
			Size:    size,
			Quality: quality,
		},
		ExpectedOutputs: []executor.OutputContract{
			{RelPath: "out/generated.png", Required: true, MaxBytes: maxMaterialImageBytes},
		},
		BeforeDispatch: func(dCtx context.Context) error {
			return s.recordModelDispatch(dCtx, projectID, taskID, "")
		},
	}, func(ev executor.ExecEvent) {
		s.AppendTaskTrace(projectID, taskID, ev)
	})
	if err != nil {
		return nil, err
	}
	_ = s.RecordExecutorRun(ctx, ExecutorRunReceipt{
		RunID:         res.RunID,
		ProjectID:     projectID,
		TaskID:        taskID,
		Role:          executor.RoleMultimodal,
		Engine:        res.Engine,
		ProfileID:     res.ProfileID,
		ResolvedModel: res.ResolvedModel,
		DurationMs:    res.DurationMs,
		GateStatus:    "passed",
	})
	return res.Outputs["out/generated.png"].Content, nil
}
