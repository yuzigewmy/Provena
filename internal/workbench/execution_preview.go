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
	"os"
	"path/filepath"
	"slices"
	"strings"

	"research-agent/internal/executor"
	"research-agent/internal/inference"
)

var (
	errInvalidExecutionScope = errors.New("invalid execution scope selection")
	errExecutionScopeChanged = errors.New("execution scope or route changed before dispatch")
)

type previewChangedError struct {
	Differences   []string         `json:"differences"`
	LatestPreview ExecutionPreview `json:"latestPreview"`
}

func (e *previewChangedError) Error() string {
	if e == nil || len(e.Differences) == 0 {
		return "启动预览对应的模型路由或项目资料已变更，请核对最新预览后重新确认。"
	}
	return "启动预览对应的授权上下文已变更（" + strings.Join(e.Differences, "；") + "），请核对最新预览后重新确认。"
}

type ExecutionPreviewStep struct {
	Key           string   `json:"key"`
	Title         string   `json:"title"`
	RequiresModel bool     `json:"requiresModel"`
	WillPause     bool     `json:"willPause"`
	Reason        string   `json:"reason,omitempty"`
	Conditions    []string `json:"conditions,omitempty"`
}

type ExecutionPreviewItem struct {
	Kind      string `json:"kind"`
	ID        string `json:"id,omitempty"`
	Label     string `json:"label"`
	Path      string `json:"path,omitempty"`
	VersionID string `json:"versionId,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Note      string `json:"note,omitempty"`
}

type ExecutionPreview struct {
	WorkflowKey     string                 `json:"workflowKey"`
	ScopeMode       string                 `json:"scopeMode"`
	Steps           []ExecutionPreviewStep `json:"steps"`
	Role            executor.Role          `json:"role"`
	Engine          executor.EngineKind    `json:"engine,omitempty"`
	ProfileID       string                 `json:"profileId,omitempty"`
	Model           string                 `json:"model,omitempty"`
	Dispatchable    bool                   `json:"dispatchable"`
	AccessibleItems []ExecutionPreviewItem `json:"accessibleItems"`
	PromptItems     []ExecutionPreviewItem `json:"promptItems"`
	DynamicNote     string                 `json:"dynamicNote"`
	WebSearch       bool                   `json:"webSearch"`
	PeerEnabled     bool                   `json:"peerEnabled"`
	Outputs         []string               `json:"outputs"`
	PreviewHash     string                 `json:"previewHash"`
}

type workflowFrozenFilePin struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId"`
	SHA256    string `json:"sha256"`
}

type workflowFrozenMaterialPin struct {
	MaterialID string `json:"materialId"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
}

type workflowFrozenScope struct {
	Bound            bool                        `json:"bound"`
	ScopeMode        string                      `json:"scopeMode"`
	PreviewHash      string                      `json:"previewHash,omitempty"`
	Role             executor.Role               `json:"role"`
	Engine           executor.EngineKind         `json:"engine,omitempty"`
	ProfileID        string                      `json:"profileId,omitempty"`
	Model            string                      `json:"model,omitempty"`
	AllowWebSearch   bool                        `json:"allowWebSearch"`
	EnablePeerMCP    bool                        `json:"enablePeerMcp"`
	WorkspaceFiles   []workflowFrozenFilePin     `json:"workspaceFiles"`
	Materials        []workflowFrozenMaterialPin `json:"materials"`
	BlackboardSHA256 string                      `json:"blackboardSha256,omitempty"`
	CitationDOIs     []string                    `json:"citationDois,omitempty"`
}

type resolvedPreviewRoute struct {
	Role           executor.Role
	Engine         executor.EngineKind
	ProfileID      string
	Model          string
	Dispatchable   bool
	AllowWebSearch bool
	EnablePeerMCP  bool
}

func resolveWorkflowExecutionRoute(
	ctx context.Context,
	store *Store,
	bridge *ExecutorBridge,
	legacyModel *inference.Client,
	models workflowModels,
	projectID string,
	templateID string,
	requestedModelID string,
	reqAllowWebSearch *bool,
	reqEnablePeerMCP *bool,
) resolvedPreviewRoute {
	out := resolvedPreviewRoute{
		Role: executor.RoleWorkflowExecute,
	}
	if bridge != nil && (bridge.MockRuntime != nil || (bridge.Store != nil && bridge.CCSwitch != nil)) {
		if bridge.MockRuntime != nil && (bridge.CCSwitch == nil || bridge.Store == nil) {
			out.Engine = executor.EngineCodexCLI
			out.ProfileID = "mock"
			out.Model = "mock-cli"
			out.Dispatchable = true
			out.AllowWebSearch = true
			out.EnablePeerMCP = true
		} else {
			resolved, route, eval, _ := bridge.resolveCandidate(ctx, executor.TaskSpec{
				ProjectID: projectID,
				Role:      executor.RoleWorkflowExecute,
			})
			out.Engine = eval.Engine
			if resolved.ID != "" {
				out.ProfileID = resolved.ID
			} else {
				out.ProfileID = eval.ResolvedProfileID
			}
			if resolved.Model != "" {
				out.Model = resolved.Model
			} else {
				out.Model = eval.Model
			}
			out.Dispatchable = eval.Dispatchable
			out.AllowWebSearch = route.AllowWebSearch
			out.EnablePeerMCP = route.EnablePeerMCP
			if !out.Dispatchable && bridge.MockRuntime != nil {
				out.Engine = executor.EngineCodexCLI
				if out.ProfileID == "" {
					out.ProfileID = "mock"
				}
				if out.Model == "" {
					out.Model = "mock-cli"
				}
				out.Dispatchable = true
			}
		}
		if reqAllowWebSearch != nil && !*reqAllowWebSearch {
			out.AllowWebSearch = false
		}
		if reqEnablePeerMCP != nil && !*reqEnablePeerMCP {
			out.EnablePeerMCP = false
		}
		return out
	}

	modelID := requestedModelID
	if modelID == "" {
		modelID = models.defaultID(templateID)
	}
	opt := models.option(modelID)
	if opt.Model != "" {
		out.Engine = executor.EngineDirectHTTP
		out.ProfileID = modelID
		out.Model = opt.Model
		out.Dispatchable = true
	} else if legacyModel != nil {
		mName, _ := legacyModel.ModelInfo()
		out.Engine = executor.EngineDirectHTTP
		out.ProfileID = defaultModelID
		out.Model = mName
		out.Dispatchable = true
	}
	out.AllowWebSearch = false
	out.EnablePeerMCP = false
	return out
}

func computeExecutionPreviewHash(p ExecutionPreview) string {
	type hashStep struct {
		Key           string `json:"key"`
		RequiresModel bool   `json:"requiresModel"`
		WillPause     bool   `json:"willPause"`
		Reason        string `json:"reason,omitempty"`
	}
	type hashItem struct {
		Kind      string `json:"kind"`
		ID        string `json:"id,omitempty"`
		Path      string `json:"path,omitempty"`
		VersionID string `json:"versionId,omitempty"`
		SHA256    string `json:"sha256,omitempty"`
	}
	steps := make([]hashStep, 0, len(p.Steps))
	for _, s := range p.Steps {
		steps = append(steps, hashStep{
			Key:           s.Key,
			RequiresModel: s.RequiresModel,
			WillPause:     s.WillPause,
			Reason:        s.Reason,
		})
	}
	acc := make([]hashItem, 0, len(p.AccessibleItems))
	for _, it := range p.AccessibleItems {
		acc = append(acc, hashItem{
			Kind:      it.Kind,
			ID:        it.ID,
			Path:      it.Path,
			VersionID: it.VersionID,
			SHA256:    it.SHA256,
		})
	}
	prm := make([]hashItem, 0, len(p.PromptItems))
	for _, it := range p.PromptItems {
		prm = append(prm, hashItem{
			Kind:      it.Kind,
			ID:        it.ID,
			Path:      it.Path,
			VersionID: it.VersionID,
			SHA256:    it.SHA256,
		})
	}
	canonical := struct {
		WorkflowKey     string              `json:"workflowKey"`
		ScopeMode       string              `json:"scopeMode"`
		Role            executor.Role       `json:"role"`
		Engine          executor.EngineKind `json:"engine"`
		ProfileID       string              `json:"profileId"`
		Model           string              `json:"model"`
		WebSearch       bool                `json:"webSearch"`
		PeerEnabled     bool                `json:"peerEnabled"`
		Steps           []hashStep          `json:"steps"`
		AccessibleItems []hashItem          `json:"accessibleItems"`
		PromptItems     []hashItem          `json:"promptItems"`
		Outputs         []string            `json:"outputs"`
	}{
		WorkflowKey:     p.WorkflowKey,
		ScopeMode:       p.ScopeMode,
		Role:            p.Role,
		Engine:          p.Engine,
		ProfileID:       p.ProfileID,
		Model:           p.Model,
		WebSearch:       p.WebSearch,
		PeerEnabled:     p.PeerEnabled,
		Steps:           steps,
		AccessibleItems: acc,
		PromptItems:     prm,
		Outputs:         p.Outputs,
	}
	raw, _ := json.Marshal(canonical)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func stringDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func expectedOutputsForWorkflow(key string, stages []workflowStage) []string {
	seen := map[string]bool{}
	var out []string
	add := func(label string) {
		if label != "" && !seen[label] {
			seen[label] = true
			out = append(out, label)
		}
	}
	for _, st := range stages {
		add(fmt.Sprintf("workflow:%s/%s.md", key, st.key))
	}
	if key == patentDisclosureWorkflow {
		add("workflow:figures/*.svg")
	}
	if isSoftwareRegistrationWorkflow(key) {
		add("workflow:software-bundle.zip")
	}
	return out
}

func listWorkspaceFilesInTx(ctx context.Context, tx *sql.Tx, projectID string, limit int) ([]WorkspaceFile, error) {
	if projectID == "" {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT `+workspaceFileColumns+`
		FROM workspace_versions
		WHERE project_id = ?
		  AND ordinal IN (SELECT MAX(ordinal) FROM workspace_versions WHERE project_id = ? GROUP BY path)
		ORDER BY ordinal DESC
		LIMIT ?
	`, projectID, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []WorkspaceFile
	for rows.Next() {
		var f WorkspaceFile
		if err := rows.Scan(&f.ordinal, &f.Path, &f.VersionID, &f.SHA256, &f.Size, &f.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, f)
	}
	return items, rows.Err()
}

func resolveExplicitWorkspaceFilesInTx(ctx context.Context, tx *sql.Tx, projectID string, versionIDs []string) ([]WorkspaceFile, error) {
	if len(versionIDs) == 0 {
		return []WorkspaceFile{}, nil
	}
	if projectID == "" || len(versionIDs) > 40 {
		return nil, errInvalidExecutionScope
	}
	seen := make(map[string]bool, len(versionIDs))
	seenPath := make(map[string]bool, len(versionIDs))
	out := make([]WorkspaceFile, 0, len(versionIDs))
	for _, vid := range versionIDs {
		vid = strings.TrimSpace(vid)
		if !validRequestID(vid) || seen[vid] {
			return nil, errInvalidExecutionScope
		}
		seen[vid] = true
		var f WorkspaceFile
		err := tx.QueryRowContext(ctx, `
			SELECT ordinal, path, version_id, sha256, size, created_at
			FROM workspace_versions
			WHERE project_id = ? AND version_id = ?
		`, projectID, vid).Scan(&f.ordinal, &f.Path, &f.VersionID, &f.SHA256, &f.Size, &f.CreatedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, errInvalidExecutionScope
			}
			return nil, err
		}
		if f.Size > 512<<10 || seenPath[f.Path] {
			return nil, errInvalidExecutionScope
		}
		seenPath[f.Path] = true
		out = append(out, f)
	}
	return out, nil
}

func listMaterialsInTx(ctx context.Context, tx *sql.Tx, projectID string, limit int) ([]Material, error) {
	if projectID == "" {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT `+materialColumns+`
		FROM materials
		WHERE project_id = ?
		ORDER BY ordinal DESC
		LIMIT ?
	`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Material
	for rows.Next() {
		var m Material
		if err := rows.Scan(&m.ordinal, &m.MaterialID, &m.Name, &m.SHA256, &m.Size, &m.Kind, &m.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func resolveExplicitMaterialsInTx(ctx context.Context, tx *sql.Tx, projectID string, materialIDs []string) ([]Material, error) {
	if len(materialIDs) == 0 {
		return []Material{}, nil
	}
	if projectID == "" || len(materialIDs) > 40 {
		return nil, errInvalidExecutionScope
	}
	seen := make(map[string]bool, len(materialIDs))
	out := make([]Material, 0, len(materialIDs))
	for _, mid := range materialIDs {
		mid = strings.TrimSpace(mid)
		if !validRequestID(mid) || seen[mid] {
			return nil, errInvalidExecutionScope
		}
		seen[mid] = true
		var m Material
		err := tx.QueryRowContext(ctx, `
			SELECT `+materialColumns+`
			FROM materials
			WHERE project_id = ? AND material_id = ?
		`, projectID, mid).Scan(&m.ordinal, &m.MaterialID, &m.Name, &m.SHA256, &m.Size, &m.Kind, &m.CreatedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, errInvalidExecutionScope
			}
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func loadBlackboardSHAInTx(ctx context.Context, tx *sql.Tx, objectsDir, projectID string) string {
	if projectID == "" {
		return ""
	}
	if f, err := currentWorkspaceFile(ctx, tx, projectID, manuscriptBlackboardPath); err == nil {
		return f.SHA256
	}
	_ = objectsDir
	return ""
}

func buildWorkflowPreviewInTx(
	ctx context.Context,
	s *Store,
	tx *sql.Tx,
	projectID string,
	templateID string,
	title string,
	goal string,
	hitlMode string,
	turnMode string,
	route resolvedPreviewRoute,
	req workflowRequest,
) (ExecutionPreview, workflowFrozenScope, string, int, error) {
	key := projectWorkflowKey(templateID)
	if key == "" {
		return ExecutionPreview{}, workflowFrozenScope{}, "", 0, errWorkflowState
	}
	checkpoints := defaultTemplateCheckpoints(key)
	if req.Checkpoints != nil {
		checkpoints = *req.Checkpoints
	}
	checkpoints = workflowCheckpoints(checkpoints, turnMode)

	var (
		optionsJSON string
		target      int
		err         error
	)
	if projectID != "" {
		optionsJSON, target, err = workflowStartSettings(ctx, tx, projectID, key, workflowStart, req)
		if err != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
		}
	} else {
		// Zero-project template preview (CreateProjectForm before project row exists).
		fakeTx := tx
		optionsJSON, target, err = workflowStartSettings(ctx, fakeTx, "", key, workflowStart, req)
		if err != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
		}
	}

	stages := workflowStagesForRun(key, optionsJSON)
	endIdx, err := workflowEndIndex(stages, req.ThroughStep)
	if err != nil {
		return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
	}
	startCfg := parseWorkflowRunConfig(optionsJSON)
	startStep := 0
	for startStep < len(stages) && slices.Contains(startCfg.SkippedSteps, stages[startStep].key) {
		startStep++
	}
	if startStep >= len(stages) || (endIdx != workflowThroughLast && startStep > endIdx) {
		return ExecutionPreview{}, workflowFrozenScope{}, "", 0, errWorkflowRange
	}
	lastRunIdx := len(stages) - 1
	if endIdx != workflowThroughLast && endIdx < lastRunIdx {
		lastRunIdx = endIdx
	}

	var runnableIndices []int
	for idx := startStep; idx <= lastRunIdx; idx++ {
		if slices.Contains(startCfg.SkippedSteps, stages[idx].key) {
			continue
		}
		runnableIndices = append(runnableIndices, idx)
	}

	previewSteps := make([]ExecutionPreviewStep, 0, len(runnableIndices))
	for pos, idx := range runnableIndices {
		st := stages[idx]
		hasNextInFullWorkflow := false
		nextIdx := idx + 1
		for nextIdx < len(stages) && slices.Contains(startCfg.SkippedSteps, stages[nextIdx].key) {
			nextIdx++
		}
		if nextIdx < len(stages) {
			hasNextInFullWorkflow = true
		}
		isLastInScope := pos == len(runnableIndices)-1
		willPause := false
		reason := ""
		if hasNextInFullWorkflow {
			switch {
			case (checkpoints || hitlMode == hitlStepByStep) && key == topicWorkflow && idx == topicShortlistStep:
				willPause = true
				reason = "WAITING_TOPIC_CHOICE"
			case isLastInScope && endIdx >= 0 && nextIdx > endIdx:
				willPause = true
				reason = "RANGE_COMPLETED"
			case hitlMode == hitlStepByStep:
				willPause = true
				reason = "STEP_BY_STEP_REVIEW"
			case turnMode == turnModeConfirmAll:
				willPause = true
				reason = "TURN_CONFIRM_ALL"
			case checkpoints && st.checkpoint:
				willPause = true
				reason = "HARD_CHECKPOINT"
			}
		}
		var conds []string
		if st.prompt != "" {
			conds = []string{
				"SMART_PAUSE_REPAIR_FAILED",
				"SMART_PAUSE_CLAIM_REFUTED",
				"SMART_PAUSE_BUDGET_CAP",
				"MODEL_RUN_BUDGET_EXCEEDED",
			}
		}
		previewSteps = append(previewSteps, ExecutionPreviewStep{
			Key:           st.key,
			Title:         st.title,
			RequiresModel: st.prompt != "",
			WillPause:     willPause,
			Reason:        reason,
			Conditions:    conds,
		})
	}

	explicitRequested := req.WorkspaceVersionIDs != nil || req.MaterialIDs != nil
	scopeMode := "legacy_project"
	if explicitRequested || projectID == "" {
		scopeMode = "explicit"
	}

	var wsFiles []WorkspaceFile
	if req.WorkspaceVersionIDs != nil {
		wsFiles, err = resolveExplicitWorkspaceFilesInTx(ctx, tx, projectID, *req.WorkspaceVersionIDs)
		if err != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
		}
	} else if projectID != "" {
		allWS, lErr := listWorkspaceFilesInTx(ctx, tx, projectID, 40)
		if lErr != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, lErr
		}
		for _, f := range allWS {
			if f.Size <= 512<<10 {
				wsFiles = append(wsFiles, f)
			}
		}
	}

	var mats []Material
	if req.MaterialIDs != nil {
		mats, err = resolveExplicitMaterialsInTx(ctx, tx, projectID, *req.MaterialIDs)
		if err != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
		}
	} else if projectID != "" {
		allMats, mErr := listMaterialsInTx(ctx, tx, projectID, 40)
		if mErr != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, mErr
		}
		for _, m := range allMats {
			if _, statErr := os.Stat(filepath.Join(s.objectsDir, m.SHA256)); statErr == nil {
				mats = append(mats, m)
			}
		}
	}

	usesLit := key == reviewWorkflow || key == paperWorkflow || key == topicWorkflow || isProposalWorkflow(key) ||
		isCourseWorkflow(key) || expandedWorkflowUsesLiterature(key)
	var litSources []reviewSource
	if projectID != "" && (usesLit || !explicitRequested) {
		limit := target
		if limit <= 0 {
			if usesLit {
				limit = defaultReviewTarget
			} else {
				limit = 80
			}
		}
		litSources, err = freezeLiteratureSources(ctx, tx, projectID, limit)
		if err != nil {
			return ExecutionPreview{}, workflowFrozenScope{}, "", 0, err
		}
	}

	bbSHA := ""
	if projectID != "" && !explicitRequested {
		bbSHA = loadBlackboardSHAInTx(ctx, tx, s.objectsDir, projectID)
	}

	usesCLISandbox := route.Engine == executor.EngineClaudeCLI || route.Engine == executor.EngineCodexCLI
	accessible := make([]ExecutionPreviewItem, 0, len(wsFiles)+len(mats)+2)
	frozenFiles := make([]workflowFrozenFilePin, 0, len(wsFiles))
	for _, f := range wsFiles {
		frozenFiles = append(frozenFiles, workflowFrozenFilePin{
			Path:      f.Path,
			VersionID: f.VersionID,
			SHA256:    f.SHA256,
		})
		if usesCLISandbox {
			accessible = append(accessible, ExecutionPreviewItem{
				Kind:      "workspace_file",
				ID:        f.VersionID,
				Label:     f.Path,
				Path:      f.Path,
				VersionID: f.VersionID,
				SHA256:    f.SHA256,
			})
		}
	}
	frozenMats := make([]workflowFrozenMaterialPin, 0, len(mats))
	for _, m := range mats {
		frozenMats = append(frozenMats, workflowFrozenMaterialPin{
			MaterialID: m.MaterialID,
			Name:       m.Name,
			SHA256:     m.SHA256,
		})
		if usesCLISandbox {
			note := "只读挂载 (0444)"
			if isTableMaterialName(m.Name) && m.Size <= 4<<20 {
				note = "只读挂载（表格 PII 脱敏副本）"
			}
			accessible = append(accessible, ExecutionPreviewItem{
				Kind:   "material",
				ID:     m.MaterialID,
				Label:  m.Name,
				SHA256: m.SHA256,
				Note:   note,
			})
		}
	}
	if usesCLISandbox && bbSHA != "" {
		accessible = append(accessible, ExecutionPreviewItem{
			Kind:   "blackboard",
			Label:  manuscriptBlackboardPath,
			Path:   manuscriptBlackboardPath,
			SHA256: bbSHA,
		})
	}
	citationDOIs := make([]string, 0, len(litSources))
	for _, src := range litSources {
		citationDOIs = append(citationDOIs, src.DOI)
	}
	if usesCLISandbox && len(litSources) > 0 {
		litRaw, _ := json.Marshal(citationDOIs)
		accessible = append(accessible, ExecutionPreviewItem{
			Kind:   "literature",
			Label:  fmt.Sprintf(".provena/verified-sources.json（%d 篇已登记文献）", len(litSources)),
			SHA256: stringDigest(string(litRaw)),
		})
	}

	promptItems := make([]ExecutionPreviewItem, 0, 6)
	metaDigest := stringDigest(title + "\n" + templateID + "\n" + goal)
	promptItems = append(promptItems, ExecutionPreviewItem{
		Kind:   "prompt_param",
		Label:  "项目题目、模板与研究目标",
		SHA256: metaDigest,
	})
	if optionsJSON != "" && optionsJSON != "{}" {
		promptItems = append(promptItems, ExecutionPreviewItem{
			Kind:   "prompt_param",
			Label:  "本轮工作流配置与补充要求",
			SHA256: stringDigest(optionsJSON),
		})
	}
	for _, ev := range startCfg.EvidenceTasks {
		promptItems = append(promptItems, ExecutionPreviewItem{
			Kind:      "evidence_task",
			ID:        ev.TaskID,
			Label:     fmt.Sprintf("配对计算回执：%s", ev.InputPath),
			Path:      ev.InputPath,
			VersionID: ev.InputVersionID,
			SHA256:    ev.InputSHA256,
		})
	}
	if usesLit && len(litSources) > 0 {
		litRaw, _ := json.Marshal(litSources)
		promptItems = append(promptItems, ExecutionPreviewItem{
			Kind:   "literature",
			Label:  fmt.Sprintf("本轮固定文献摘要元数据（%d 篇）", len(litSources)),
			SHA256: stringDigest(string(litRaw)),
		})
	}
	if len(runnableIndices) > 1 {
		promptItems = append(promptItems, ExecutionPreviewItem{
			Kind:  "step_history",
			Label: "本轮前序已完成步骤产物（按步骤顺序串联）",
		})
	}

	outputs := expectedOutputsForWorkflow(key, stages)
	preview := ExecutionPreview{
		WorkflowKey:     key,
		ScopeMode:       scopeMode,
		Steps:           previewSteps,
		Role:            route.Role,
		Engine:          route.Engine,
		ProfileID:       route.ProfileID,
		Model:           route.Model,
		Dispatchable:    route.Dispatchable,
		AccessibleItems: accessible,
		PromptItems:     promptItems,
		DynamicNote:     "「沙箱可读」仅挂载至本机临时运行目录供 CLI 按需查阅，不等同于已外发字节；「明确放入请求」随步骤提示词直接发送，动态工具读取不做事前精确字节承诺。",
		WebSearch:       route.AllowWebSearch,
		PeerEnabled:     route.EnablePeerMCP,
		Outputs:         outputs,
	}
	preview.PreviewHash = computeExecutionPreviewHash(preview)

	frozen := workflowFrozenScope{
		Bound:            req.PreviewHash != "" || explicitRequested || req.AllowWebSearch != nil || req.EnablePeerMCP != nil,
		ScopeMode:        scopeMode,
		PreviewHash:      preview.PreviewHash,
		Role:             route.Role,
		Engine:           route.Engine,
		ProfileID:        route.ProfileID,
		Model:            route.Model,
		AllowWebSearch:   route.AllowWebSearch,
		EnablePeerMCP:    route.EnablePeerMCP,
		WorkspaceFiles:   frozenFiles,
		Materials:        frozenMats,
		BlackboardSHA256: bbSHA,
		CitationDOIs:     citationDOIs,
	}
	return preview, frozen, optionsJSON, target, nil
}

func injectFrozenScopeIntoOptions(optionsJSON string, frozen workflowFrozenScope) (string, error) {
	if !frozen.Bound {
		return optionsJSON, nil
	}
	base := map[string]any{}
	if optionsJSON != "" && optionsJSON != "{}" {
		if err := json.Unmarshal([]byte(optionsJSON), &base); err != nil {
			return "", err
		}
	}
	base["frozenScope"] = frozen
	encoded, err := json.Marshal(base)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// promptSafeOptionsJSON strips internal frozenScope authorization pins so raw authorization
// records are never concatenated into model prompts.
func promptSafeOptionsJSON(optionsJSON string) string {
	if optionsJSON == "" || optionsJSON == "{}" || !strings.Contains(optionsJSON, `"frozenScope"`) {
		return optionsJSON
	}
	var base map[string]any
	if err := json.Unmarshal([]byte(optionsJSON), &base); err != nil {
		return optionsJSON
	}
	delete(base, "frozenScope")
	if len(base) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(base)
	if err != nil {
		return optionsJSON
	}
	return string(encoded)
}

func parseWorkflowFrozenScope(optionsJSON string) *workflowFrozenScope {
	if optionsJSON == "" || optionsJSON == "{}" || !strings.Contains(optionsJSON, `"frozenScope"`) {
		return nil
	}
	var wrapper struct {
		FrozenScope *workflowFrozenScope `json:"frozenScope"`
	}
	if err := json.Unmarshal([]byte(optionsJSON), &wrapper); err != nil || wrapper.FrozenScope == nil || !wrapper.FrozenScope.Bound {
		return nil
	}
	return wrapper.FrozenScope
}

func diffExecutionPreviews(expectedHash string, current ExecutionPreview) []string {
	var diffs []string
	if current.PreviewHash != expectedHash {
		diffs = append(diffs, fmt.Sprintf("最新预览摘要 %s 与确认时 %s 不一致", current.PreviewHash[:min(12, len(current.PreviewHash))], expectedHash[:min(12, len(expectedHash))]))
	}
	if current.Engine != "" || current.ProfileID != "" || current.Model != "" {
		diffs = append(diffs, fmt.Sprintf("当前有效路由：%s / %s (%s)", current.Engine, current.ProfileID, current.Model))
	}
	diffs = append(diffs, fmt.Sprintf("当前沙箱可读项 %d 项、提示词固定项 %d 项（联网检索=%v，同伴审稿=%v）",
		len(current.AccessibleItems), len(current.PromptItems), current.WebSearch, current.PeerEnabled))
	return diffs
}

// verifyAndMaterializeFrozenWorkflowScope checks before CLI dispatch that the active route
// and current project workspace/materials have not exceeded the authorization frozen at workflow start.
func (s *Store) verifyAndMaterializeFrozenWorkflowScope(
	ctx context.Context,
	bridge *ExecutorBridge,
	projectID string,
	frozen *workflowFrozenScope,
	spec *executor.TaskSpec,
) (SmartPauseDecision, error) {
	if frozen == nil || !frozen.Bound {
		return SmartPauseDecision{}, nil
	}
	route := resolveWorkflowExecutionRoute(
		ctx,
		s,
		bridge,
		nil,
		workflowModels{},
		projectID,
		"",
		"",
		&frozen.AllowWebSearch,
		&frozen.EnablePeerMCP,
	)
	if !route.Dispatchable || route.Engine != frozen.Engine || route.ProfileID != frozen.ProfileID || route.Model != frozen.Model {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "EXECUTION_SCOPE_CHANGED",
			Message: fmt.Sprintf("执行前授权核对暂停：模型路由已从启动确认时的 %s/%s (%s) 变更为 %s/%s (%s)，请核对后继续。",
				frozen.Engine, frozen.ProfileID, frozen.Model, route.Engine, route.ProfileID, route.Model),
		}, nil
	}

	// Check current workspace files against frozen pins:
	// 1. In legacy_project mode, any newly added workspace file or modified version not produced by this workflow run exceeds authorization.
	// 2. For every pinned workspace path, if the current workspace version moved to a different version/SHA256, pause rather than silently reading the new version or stale version without consent.
	currentWS, err := s.listWorkspaceFiles(ctx, projectID, "", "", "", 0, 50)
	if err != nil {
		return SmartPauseDecision{}, err
	}
	currentByPath := make(map[string]WorkspaceFile, len(currentWS))
	for _, f := range currentWS {
		if f.Size <= 512<<10 {
			currentByPath[f.Path] = f
		}
	}
	pinnedByPath := make(map[string]workflowFrozenFilePin, len(frozen.WorkspaceFiles))
	for _, pin := range frozen.WorkspaceFiles {
		pinnedByPath[pin.Path] = pin
		if cur, exists := currentByPath[pin.Path]; !exists || cur.VersionID != pin.VersionID || cur.SHA256 != pin.SHA256 {
			return SmartPauseDecision{
				ShouldPause: true,
				ReasonCode:  "EXECUTION_SCOPE_CHANGED",
				Message:     fmt.Sprintf("执行前授权核对暂停：已授权工作区文件 %s 的当前版本已变更（原授权版本 %s），请重新确认范围后继续。", pin.Path, pin.VersionID),
			}, nil
		}
	}
	if frozen.ScopeMode == "legacy_project" {
		for path := range currentByPath {
			if path == manuscriptBlackboardPath {
				continue
			}
			if _, ok := pinnedByPath[path]; !ok {
				return SmartPauseDecision{
					ShouldPause: true,
					ReasonCode:  "EXECUTION_SCOPE_CHANGED",
					Message:     fmt.Sprintf("执行前授权核对暂停：工作区新增了未在启动预览中授权的文件 %s，请重新确认范围后继续。", path),
				}, nil
			}
		}
	}

	currentMats, err := s.listMaterials(ctx, projectID, "", 0, 50)
	if err != nil {
		return SmartPauseDecision{}, err
	}
	currentMatByID := make(map[string]Material, len(currentMats))
	for _, m := range currentMats {
		currentMatByID[m.MaterialID] = m
	}
	pinnedMatByID := make(map[string]workflowFrozenMaterialPin, len(frozen.Materials))
	for _, pin := range frozen.Materials {
		pinnedMatByID[pin.MaterialID] = pin
		if cur, exists := currentMatByID[pin.MaterialID]; !exists || cur.SHA256 != pin.SHA256 {
			return SmartPauseDecision{
				ShouldPause: true,
				ReasonCode:  "EXECUTION_SCOPE_CHANGED",
				Message:     fmt.Sprintf("执行前授权核对暂停：已授权资料 %s 已变更或被移除，请重新确认范围后继续。", pin.Name),
			}, nil
		}
	}
	if frozen.ScopeMode == "legacy_project" {
		for id, m := range currentMatByID {
			if _, ok := pinnedMatByID[id]; !ok {
				return SmartPauseDecision{
					ShouldPause: true,
					ReasonCode:  "EXECUTION_SCOPE_CHANGED",
					Message:     fmt.Sprintf("执行前授权核对暂停：项目新增了未在启动预览中授权的资料 %s，请重新确认范围后继续。", m.Name),
				}, nil
			}
		}
	}

	// Materialize strict ExplicitScope mounts onto TaskSpec!
	spec.ExplicitScope = true
	spec.AllowWebSearch = frozen.AllowWebSearch
	spec.EnablePeerMCP = frozen.EnablePeerMCP
	spec.WorkspaceFiles = make([]executor.VersionedFile, 0, len(frozen.WorkspaceFiles))
	for _, pin := range frozen.WorkspaceFiles {
		vf, vErr := s.workspaceVersion(ctx, projectID, pin.VersionID)
		if vErr != nil {
			return SmartPauseDecision{}, vErr
		}
		doc, dErr := s.readWorkspaceDocument(vf)
		if dErr != nil {
			return SmartPauseDecision{}, dErr
		}
		spec.WorkspaceFiles = append(spec.WorkspaceFiles, executor.VersionedFile{
			Path:      vf.Path,
			VersionID: vf.VersionID,
			SHA256:    vf.SHA256,
			Content:   doc.Content,
		})
	}
	spec.ReadOnlyMaterials = make([]executor.MaterialMount, 0, len(frozen.Materials))
	for _, pin := range frozen.Materials {
		m := currentMatByID[pin.MaterialID]
		objPath := filepath.Join(s.objectsDir, m.SHA256)
		if _, statErr := os.Stat(objPath); statErr != nil {
			continue
		}
		if isTableMaterialName(m.Name) && m.Size <= 4<<20 {
			if raw, rErr := os.ReadFile(objPath); rErr == nil {
				masked, _ := maskPIIText(string(raw))
				spec.ReadOnlyMaterials = append(spec.ReadOnlyMaterials, executor.MaterialMount{
					Name:      m.Name,
					Content:   []byte(masked),
					PIIMasked: true,
				})
				continue
			}
		}
		spec.ReadOnlyMaterials = append(spec.ReadOnlyMaterials, executor.MaterialMount{
			Name:       m.Name,
			SourcePath: objPath,
		})
	}
	if frozen.BlackboardSHA256 != "" {
		if _, raw, sha, bbErr := s.loadProjectBlackboard(ctx, projectID); bbErr == nil && len(raw) > 0 && sha == frozen.BlackboardSHA256 {
			spec.BlackboardJSON = raw
		}
	}
	if len(frozen.CitationDOIs) > 0 {
		if allCitations, cErr := s.listCitations(ctx, projectID, 0, -1); cErr == nil {
			byDOI := make(map[string]Citation, len(allCitations))
			for _, c := range allCitations {
				byDOI[c.DOI] = c
			}
			sources := make([]reviewSource, 0, len(frozen.CitationDOIs))
			for _, doi := range frozen.CitationDOIs {
				if c, ok := byDOI[doi]; ok {
					sources = append(sources, reviewSource{
						Key: citationKey(c.DOI), DOI: c.DOI, Title: c.Title,
						Journal: c.Journal, Year: c.Year, Language: c.Language,
						Excerpt: excerptRunes(c.Abstract, 360), CheckedAt: c.VerifiedAt,
					})
				}
			}
			if len(sources) > 0 {
				if raw, mErr := json.MarshalIndent(sources, "", "  "); mErr == nil {
					spec.VerifiedSourcesJSON = raw
				}
			}
		}
	}
	return SmartPauseDecision{}, nil
}

type templateWorkflowPreviewInput struct {
	TemplateID string `json:"templateId"`
	Title      string `json:"title"`
	Goal       string `json:"goal"`
	workflowRequest
}

func (api workflows) preview(w http.ResponseWriter, r *http.Request) {
	var input workflowRequest
	if !readJSON(w, r, &input, 6*maxPaperOutlineBytes+(4<<10)) {
		return
	}
	if input.ModelID != "" && input.ModelID != defaultModelID && input.ModelID != alternateWorkflowModelID {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择启动本轮工作流所用的模型。")
		return
	}
	input.models = api.models
	projectID := r.PathValue("id")

	// Resolve route outside the SQLite transaction to avoid re-entering MaxOpenConns(1).
	project, err := api.store.getProject(r.Context(), projectID)
	if err != nil {
		writeTaskError(w, "preview workflow project", err)
		return
	}
	route := resolveWorkflowExecutionRoute(
		r.Context(),
		api.store,
		api.bridge,
		api.model,
		api.models,
		projectID,
		project.TemplateID,
		input.ModelID,
		input.AllowWebSearch,
		input.EnablePeerMCP,
	)

	tx, err := api.store.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeStoreError(w, "begin workflow preview tx", err)
		return
	}
	defer tx.Rollback()

	hitlMode, err := projectHITLModeInTx(r.Context(), tx, projectID)
	if err != nil {
		writeStoreError(w, "read project hitl mode for preview", err)
		return
	}
	preview, _, _, _, err := buildWorkflowPreviewInTx(
		r.Context(),
		api.store,
		tx,
		projectID,
		project.TemplateID,
		project.Title,
		project.Goal,
		hitlMode,
		"",
		route,
		input,
	)
	if err != nil {
		if errors.Is(err, errInvalidExecutionScope) {
			writeError(w, http.StatusUnprocessableEntity, "INVALID_EXECUTION_SCOPE", "请选择当前项目中有效且未超限的工作区稿件版本与资料。")
			return
		}
		writeWorkflowError(w, "preview workflow", err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (api workflows) previewTemplate(w http.ResponseWriter, r *http.Request) {
	var input templateWorkflowPreviewInput
	if !readJSON(w, r, &input, 6*maxPaperOutlineBytes+(8<<10)) {
		return
	}
	if !validProjectTemplate(input.TemplateID) || projectWorkflowKey(input.TemplateID) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择支持自动工作流的项目模板。")
		return
	}
	if input.ModelID != "" && input.ModelID != defaultModelID && input.ModelID != alternateWorkflowModelID {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择启动本轮工作流所用的模型。")
		return
	}
	input.workflowRequest.models = api.models
	route := resolveWorkflowExecutionRoute(
		r.Context(),
		api.store,
		api.bridge,
		api.model,
		api.models,
		"",
		input.TemplateID,
		input.ModelID,
		input.AllowWebSearch,
		input.EnablePeerMCP,
	)

	tx, err := api.store.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeStoreError(w, "begin template workflow preview tx", err)
		return
	}
	defer tx.Rollback()

	preview, _, _, _, err := buildWorkflowPreviewInTx(
		r.Context(),
		api.store,
		tx,
		"",
		input.TemplateID,
		strings.TrimSpace(input.Title),
		strings.TrimSpace(input.Goal),
		hitlCoPilot,
		"",
		route,
		input.workflowRequest,
	)
	if err != nil {
		if errors.Is(err, errInvalidExecutionScope) {
			writeError(w, http.StatusUnprocessableEntity, "INVALID_EXECUTION_SCOPE", "新建项目尚未包含已保存资料，启动预览仅支持零项目资料范围。")
			return
		}
		writeWorkflowError(w, "preview template workflow", err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}
