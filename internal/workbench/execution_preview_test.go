package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

type recordingExecutionRuntime struct {
	mu       sync.Mutex
	bridge   *ExecutorBridge
	specs    []executor.TaskSpec
	configs  []executor.DispatchConfig
	response func(spec executor.TaskSpec) string
}

func (r *recordingExecutionRuntime) Run(ctx context.Context, spec executor.TaskSpec, onEvent func(executor.ExecEvent)) (executor.ExecResult, error) {
	var cfg executor.DispatchConfig
	if r.bridge != nil {
		resolvedCfg, err := r.bridge.ResolveDispatch(ctx, spec)
		if err != nil {
			return executor.ExecResult{}, err
		}
		cfg = resolvedCfg
		if cfg.OnDispatch != nil {
			if err := cfg.OnDispatch(ctx); err != nil {
				return executor.ExecResult{}, err
			}
		}
	}
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.configs = append(r.configs, cfg)
	fn := r.response
	r.mu.Unlock()

	deliverable := "# 步骤产物\n\n已完成分析。"
	if fn != nil {
		deliverable = fn(spec)
	}
	return executor.ExecResult{
		RunID:         spec.RunID,
		Engine:        cfg.Engine,
		ProfileID:     cfg.ProfileID,
		ResolvedModel: cfg.Model,
		SessionID:     "sess-preview-test",
		Deliverable:   deliverable,
		Usage:         executor.UsageStats{InputTokens: 60, OutputTokens: 40, NumTurns: 1, DurationMs: 25},
	}, nil
}

func (r *recordingExecutionRuntime) ProbeEngines(context.Context) ([]executor.EngineStatus, error) {
	return []executor.EngineStatus{{Engine: executor.EngineClaudeCLI, Ready: true, Source: "mock"}}, nil
}

func (r *recordingExecutionRuntime) snapshot() ([]executor.TaskSpec, []executor.DispatchConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	specs := append([]executor.TaskSpec(nil), r.specs...)
	cfgs := append([]executor.DispatchConfig(nil), r.configs...)
	return specs, cfgs
}

func (r *recordingExecutionRuntime) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = nil
	r.configs = nil
}

func newExecutionPreviewTestRig(t *testing.T) (*Store, *ExecutorBridge, *recordingExecutionRuntime, http.Handler) {
	t.Helper()
	dataDir := t.TempDir()
	store, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runtimeRoot := filepath.Join(dataDir, "fake-runtime")
	binDir := filepath.Join(runtimeRoot, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll fake bin: %v", err)
	}
	for _, name := range []string{"claude", "codex", "node"} {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}
	t.Setenv("PROVENA_RUNTIME_DIR", runtimeRoot)

	bridge, err := NewExecutorBridge(store, dataDir, "", "http://127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewExecutorBridge: %v", err)
	}
	t.Cleanup(func() { _ = bridge.Close() })

	ctx := context.Background()
	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "claude-a",
		AppType:  ccswitch.AppClaude,
		Name:     "Claude Profile A",
		BaseURL:  "https://example.invalid/v1",
		APIKey:   "test-token-claude-profile-a",
		Model:    "claude-sonnet-4-6",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatalf("UpsertProfile claude-a: %v", err)
	}
	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "codex-b",
		AppType:  ccswitch.AppCodex,
		Name:     "Codex Profile B",
		BaseURL:  "https://example.invalid/v1",
		APIKey:   "test-token-codex-profile-b",
		Model:    "gpt-5.3-codex",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatalf("UpsertProfile codex-b: %v", err)
	}
	routes := ccswitch.DefaultRoutes()
	for i := range routes {
		routes[i].Engine = executor.EngineClaudeCLI
		routes[i].ProfileID = "claude-a"
		routes[i].AllowWebSearch = true
		routes[i].EnablePeerMCP = true
	}
	if err := store.upsertRoleRoutes(ctx, "global", routes); err != nil {
		t.Fatalf("upsertRoleRoutes: %v", err)
	}

	rec := &recordingExecutionRuntime{bridge: bridge}
	bridge.MockRuntime = rec
	handler := NewHandler(store, nil, HandlerConfig{ExecutorBridge: bridge})
	return store, bridge, rec, handler
}

func doPreviewJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Host = "127.0.0.1:8080"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func waitForWorkflowSettled(t *testing.T, store *Store, projectID string) WorkflowRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, err := store.latestWorkflow(context.Background(), projectID)
		if err == nil && run.Status != taskQueued && run.Status != taskRunning {
			return run
		}
		time.Sleep(20 * time.Millisecond)
	}
	run, _ := store.latestWorkflow(context.Background(), projectID)
	t.Fatalf("workflow did not settle; last status=%s", run.Status)
	return WorkflowRun{}
}

func TestExecutionPreviewMatchesDispatch(t *testing.T) {
	store, _, rec, handler := newExecutionPreviewTestRig(t)
	ctx := context.Background()

	// 1. Zero-project template preview: must not create project, enqueue tasks, or consume model runs.
	zeroRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/workflow/preview", map[string]any{
		"templateId":  "experiment",
		"title":       "零项目预览校验",
		"goal":        "验证建项前预览",
		"checkpoints": true,
	})
	if zeroRes.Code != http.StatusOK {
		t.Fatalf("zero-project preview status = %d, body = %s", zeroRes.Code, zeroRes.Body.String())
	}
	var zeroPreview ExecutionPreview
	if err := json.Unmarshal(zeroRes.Body.Bytes(), &zeroPreview); err != nil {
		t.Fatalf("decode zeroPreview: %v", err)
	}
	if zeroPreview.PreviewHash == "" || len(zeroPreview.AccessibleItems) != 0 || zeroPreview.Model != "claude-sonnet-4-6" {
		t.Fatalf("unexpected zeroPreview: %+v", zeroPreview)
	}
	projectsList, err := store.listProjects(ctx, projectCursor{}, 10, projectReady, "")
	if err != nil || len(projectsList) != 0 {
		t.Fatalf("zero-project preview must not create projects: len=%d err=%v", len(projectsList), err)
	}

	// Create project with two workspace files and one uploaded material to expose baseline vs explicit scope.
	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-create-a4",
		Title:      "A4 授权预览与上下文边界测试",
		TemplateID: "experiment",
		Goal:       "严格绑定外发与挂载范围",
	})
	if err != nil {
		t.Fatalf("createProject: %v", err)
	}
	mainV1Text := "# 初稿 V1\n\n第一段文字。SYNTHETIC_OUTSIDE_MARKER_ALPHA\n"
	mainV1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", "", mainV1Text)
	if err != nil {
		t.Fatalf("saveWorkspaceDocument main.md: %v", err)
	}
	extraFile, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "notes/secret.md", "", "UNSELECTED_SECRET_MARKER_OMEGA\n")
	if err != nil {
		t.Fatalf("saveWorkspaceDocument secret.md: %v", err)
	}
	if _, _, err := store.saveMaterial(ctx, proj.ProjectID, "raw.csv", bytes.NewReader([]byte("col_a,col_b\n1,2\n"))); err != nil {
		t.Fatalf("saveMaterial: %v", err)
	}

	// 2. Legacy unspecified preview must honestly disclose auto-mounted workspace files & material,
	//    reuse A1's checkpoint pause rules, and not consume model budget or enqueue tasks.
	if _, err := store.setProjectHITLMode(ctx, proj.ProjectID, hitlStepByStep); err != nil {
		t.Fatalf("setProjectHITLMode: %v", err)
	}
	legacyPrevRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/preview", map[string]any{
		"checkpoints": false,
	})
	if legacyPrevRes.Code != http.StatusOK {
		t.Fatalf("legacy preview status = %d: %s", legacyPrevRes.Code, legacyPrevRes.Body.String())
	}
	var legacyPreview ExecutionPreview
	if err := json.Unmarshal(legacyPrevRes.Body.Bytes(), &legacyPreview); err != nil {
		t.Fatalf("decode legacyPreview: %v", err)
	}
	if legacyPreview.ScopeMode != "legacy_project" || len(legacyPreview.AccessibleItems) < 3 {
		t.Fatalf("expected legacy_project preview to disclose both workspace files and material, got %+v", legacyPreview)
	}
	if len(legacyPreview.Steps) == 0 || !legacyPreview.Steps[0].WillPause || legacyPreview.Steps[0].Reason != "STEP_BY_STEP_REVIEW" {
		t.Fatalf("expected step-by-step HITL pause reason on step 0, got %+v", legacyPreview.Steps)
	}
	pAfterPreview, err := store.getProject(ctx, proj.ProjectID)
	if err != nil || pAfterPreview.ModelRunsUsed != 0 {
		t.Fatalf("preview must not consume model budget: used=%d err=%v", pAfterPreview.ModelRunsUsed, err)
	}
	_, _ = store.setProjectHITLMode(ctx, proj.ProjectID, hitlCoPilot)

	// 3. Explicit zero selection + explicit webSearch=false:
	//    Preview discloses 0 accessible items & webSearch=false, and actual TaskSpec mounts 0 files/materials!
	zeroScopeReq := map[string]any{
		"checkpoints":         true,
		"throughStep":         "scope",
		"workspaceVersionIds": []string{},
		"materialIds":         []string{},
		"allowWebSearch":      false,
	}
	zeroScopePrevRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/preview", zeroScopeReq)
	if zeroScopePrevRes.Code != http.StatusOK {
		t.Fatalf("zeroScope preview status = %d: %s", zeroScopePrevRes.Code, zeroScopePrevRes.Body.String())
	}
	var zeroScopePreview ExecutionPreview
	if err := json.Unmarshal(zeroScopePrevRes.Body.Bytes(), &zeroScopePreview); err != nil {
		t.Fatalf("decode zeroScopePreview: %v", err)
	}
	if zeroScopePreview.ScopeMode != "explicit" || len(zeroScopePreview.AccessibleItems) != 0 || zeroScopePreview.WebSearch {
		t.Fatalf("expected 0 accessibleItems and webSearch=false, got %+v", zeroScopePreview)
	}

	rec.reset()
	startZeroReq := map[string]any{
		"requestId":           "wf-start-zero-scope",
		"checkpoints":         true,
		"throughStep":         "scope",
		"workspaceVersionIds": []string{},
		"materialIds":         []string{},
		"allowWebSearch":      false,
		"previewHash":         zeroScopePreview.PreviewHash,
	}
	startZeroRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", startZeroReq)
	if startZeroRes.Code != http.StatusCreated {
		t.Fatalf("start workflow zero scope status = %d: %s", startZeroRes.Code, startZeroRes.Body.String())
	}
	settledZero := waitForWorkflowSettled(t, store, proj.ProjectID)
	if settledZero.Status != workflowRangeCompleted && settledZero.Status != workflowWaiting {
		t.Fatalf("expected plan step to settle cleanly, got status=%s", settledZero.Status)
	}
	specs, cfgs := rec.snapshot()
	if len(specs) != 1 {
		t.Fatalf("expected 1 dispatched TaskSpec, got %d", len(specs))
	}
	if !specs[0].ExplicitScope || len(specs[0].WorkspaceFiles) != 0 || len(specs[0].ReadOnlyMaterials) != 0 {
		t.Fatalf("zero-selection workflow must mount 0 workspace files and 0 materials, got files=%d mats=%d explicit=%v",
			len(specs[0].WorkspaceFiles), len(specs[0].ReadOnlyMaterials), specs[0].ExplicitScope)
	}
	if specs[0].AllowWebSearch || cfgs[0].AllowWebSearch {
		t.Fatalf("explicit allowWebSearch=false must propagate to TaskSpec (%v) and DispatchConfig (%v)",
			specs[0].AllowWebSearch, cfgs[0].AllowWebSearch)
	}
	if strings.Contains(specs[0].UserPrompt, "frozenScope") {
		t.Fatalf("raw frozenScope authorization JSON must never be concatenated into UserPrompt")
	}

	// Cancel run 1 so we can test 409 PREVIEW_CHANGED (same-path new version & profile switch) and idempotent replay.
	cancelRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/cancel", map[string]any{
		"requestId":        "wf-cancel-1",
		"runId":            settledZero.RunID,
		"expectedRevision": settledZero.Revision,
	})
	if cancelRes.Code != http.StatusOK {
		t.Fatalf("cancel run 1 status = %d: %s", cancelRes.Code, cancelRes.Body.String())
	}

	// 4. Same-path new version (同名换版) between preview and start -> 409 PREVIEW_CHANGED with diff!
	pinnedPrevRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/preview", map[string]any{
		"checkpoints":         true,
		"throughStep":         "plan",
		"workspaceVersionIds": []string{mainV1.VersionID},
		"materialIds":         []string{},
	})
	if pinnedPrevRes.Code != http.StatusOK {
		t.Fatalf("pinned preview status = %d: %s", pinnedPrevRes.Code, pinnedPrevRes.Body.String())
	}
	var pinnedPreview ExecutionPreview
	_ = json.Unmarshal(pinnedPrevRes.Body.Bytes(), &pinnedPreview)

	// Note: legacy_project preview pins current versions, so saving V2 of paper/main.md changes legacy_project previewHash!
	legacyPrevBeforeV2Res := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/preview", map[string]any{
		"checkpoints": true,
		"throughStep": "plan",
	})
	var legacyBeforeV2 ExecutionPreview
	_ = json.Unmarshal(legacyPrevBeforeV2Res.Body.Bytes(), &legacyBeforeV2)

	mainV2, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", mainV1.SHA256, "# 初稿 V2（同名换版）\n\n已更新内容。SYNTHETIC_OUTSIDE_MARKER_BETA\n")
	if err != nil {
		t.Fatalf("saveWorkspaceDocument mainV2: %v", err)
	}

	staleFileStart := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", map[string]any{
		"requestId":   "wf-stale-file",
		"checkpoints": true,
		"throughStep": "plan",
		"previewHash": legacyBeforeV2.PreviewHash,
	})
	if staleFileStart.Code != http.StatusConflict || !strings.Contains(staleFileStart.Body.String(), "PREVIEW_CHANGED") {
		t.Fatalf("expected 409 PREVIEW_CHANGED after same-path version update, got %d: %s", staleFileStart.Code, staleFileStart.Body.String())
	}

	// 5. Profile switch (切换档案) between preview and start -> 409 PREVIEW_CHANGED!
	routesB := ccswitch.DefaultRoutes()
	for i := range routesB {
		routesB[i].Engine = executor.EngineCodexCLI
		routesB[i].ProfileID = "codex-b"
		routesB[i].AllowWebSearch = true
		routesB[i].EnablePeerMCP = true
	}
	if err := store.upsertRoleRoutes(ctx, "global", routesB); err != nil {
		t.Fatalf("switch route to codex-b: %v", err)
	}
	staleProfileStart := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", map[string]any{
		"requestId":           "wf-stale-profile",
		"checkpoints":         true,
		"throughStep":         "plan",
		"workspaceVersionIds": []string{mainV1.VersionID},
		"materialIds":         []string{},
		"previewHash":         pinnedPreview.PreviewHash,
	})
	if staleProfileStart.Code != http.StatusConflict || !strings.Contains(staleProfileStart.Body.String(), "PREVIEW_CHANGED") {
		t.Fatalf("expected 409 PREVIEW_CHANGED after profile switch, got %d: %s", staleProfileStart.Code, staleProfileStart.Body.String())
	}

	// 6. Idempotent requestId replay (重放): replaying an already-completed start request ("wf-start-zero-scope")
	//    MUST succeed with 200 OK and return the original run even after files and profiles changed!
	replayRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", startZeroReq)
	if replayRes.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on idempotent requestId replay after route/file changes, got %d: %s", replayRes.Code, replayRes.Body.String())
	}

	// 7. Pre-dispatch verification: start a run pinned to codex-b + mainV2, pause at plan checkpoint,
	//    switch route back to claude-a before continuing step 2 -> must PAUSE with EXECUTION_SCOPE_CHANGED (0 CLI calls!).
	freshPrevRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/preview", map[string]any{
		"checkpoints":         true,
		"workspaceVersionIds": []string{mainV2.VersionID},
		"materialIds":         []string{},
	})
	var freshPreview ExecutionPreview
	_ = json.Unmarshal(freshPrevRes.Body.Bytes(), &freshPreview)

	rec.reset()
	run2StartRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", map[string]any{
		"requestId":           "wf-run-2",
		"checkpoints":         true,
		"workspaceVersionIds": []string{mainV2.VersionID},
		"materialIds":         []string{},
		"previewHash":         freshPreview.PreviewHash,
	})
	if run2StartRes.Code != http.StatusCreated {
		t.Fatalf("run2 start status = %d: %s", run2StartRes.Code, run2StartRes.Body.String())
	}
	run2Waiting := waitForWorkflowSettled(t, store, proj.ProjectID)
	if run2Waiting.Status != workflowWaiting {
		t.Fatalf("expected run2 to pause at checkpoint WAITING_CHECKPOINT, got %s", run2Waiting.Status)
	}
	specsRun2, _ := rec.snapshot()
	if len(specsRun2) != 2 || len(specsRun2[0].WorkspaceFiles) != 1 || specsRun2[0].WorkspaceFiles[0].VersionID != mainV2.VersionID {
		t.Fatalf("expected 2 steps (scope+plan) with strictly mainV2 mounted (excluding %s), got %+v", extraFile.Path, specsRun2)
	}

	// Now save V3 of paper/main.md while run2 is waiting; continuing without re-authorizing must trigger EXECUTION_SCOPE_CHANGED pause before CLI dispatch!
	if _, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", mainV2.SHA256, "# 初稿 V3（排队前未授权的新版本）\n"); err != nil {
		t.Fatalf("saveWorkspaceDocument mainV3: %v", err)
	}
	rec.reset()
	contRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/continue", map[string]any{
		"requestId":        "wf-run-2-continue",
		"runId":            run2Waiting.RunID,
		"expectedRevision": run2Waiting.Revision,
	})
	if contRes.Code != http.StatusAccepted {
		t.Fatalf("continue status = %d: %s", contRes.Code, contRes.Body.String())
	}
	run2Paused := waitForWorkflowSettled(t, store, proj.ProjectID)
	if run2Paused.Status != workflowPaused || run2Paused.PauseReason != "EXECUTION_SCOPE_CHANGED" {
		t.Fatalf("expected PAUSED with EXECUTION_SCOPE_CHANGED before CLI dispatch, got status=%s reason=%s msg=%s",
			run2Paused.Status, run2Paused.PauseReason, run2Paused.PauseMessage)
	}
	specsAfterBlock, _ := rec.snapshot()
	if len(specsAfterBlock) != 0 {
		t.Fatalf("CLI must NOT be invoked when frozen scope is exceeded before dispatch; got %d calls", len(specsAfterBlock))
	}

	// 8. Synthetic markers outside selection must NOT enter restricted selection_edit or conversation selected-scope turns!
	targetText := "第一段文字。"
	startByte := strings.Index(mainV1Text, targetText)
	if startByte < 0 {
		t.Fatalf("targetText not found")
	}
	rec.reset()
	rec.mu.Lock()
	rec.response = func(spec executor.TaskSpec) string {
		if spec.Role == executor.RoleSelectionEdit {
			return `{"replacement":"修订后的第一段文字。","reason":"精简表述"}`
		}
		return "仅针对所选片段的回答。"
	}
	rec.mu.Unlock()

	editRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/files/versions/"+mainV1.VersionID+"/edits", map[string]any{
		"requestId":   "sel-edit-restricted",
		"startByte":   startByte,
		"endByte":     startByte + len(targetText),
		"instruction": "润色此句",
	})
	if editRes.Code != http.StatusAccepted {
		t.Fatalf("selection edit status = %d: %s", editRes.Code, editRes.Body.String())
	}
	var editQueued selectionEdit
	_ = json.Unmarshal(editRes.Body.Bytes(), &editQueued)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r := doPreviewJSON(t, handler, http.MethodGet, "/api/v1/projects/"+proj.ProjectID+"/files/versions/"+mainV1.VersionID+"/edits/"+editQueued.EditID, nil)
		var cur selectionEdit
		_ = json.Unmarshal(r.Body.Bytes(), &cur)
		if cur.Status == taskSucceeded || cur.Status == taskFailed {
			if cur.Status != taskSucceeded {
				t.Fatalf("selection edit failed: %s", cur.Message)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	editSpecs, _ := rec.snapshot()
	if len(editSpecs) != 1 {
		t.Fatalf("expected 1 selection edit dispatch, got %d", len(editSpecs))
	}
	if !editSpecs[0].ExplicitScope || len(editSpecs[0].WorkspaceFiles) != 0 || len(editSpecs[0].ReadOnlyMaterials) != 0 {
		t.Fatalf("selection edit must not auto-mount project files/materials: files=%d mats=%d",
			len(editSpecs[0].WorkspaceFiles), len(editSpecs[0].ReadOnlyMaterials))
	}
	if strings.Contains(editSpecs[0].UserPrompt, "UNSELECTED_SECRET_MARKER_OMEGA") {
		t.Fatalf("marker from unselected workspace file leaked into selection edit prompt!")
	}

	// Conversation in "selected" contextScope with a narrow selection that excludes SYNTHETIC_OUTSIDE_MARKER_ALPHA
	// and UNSELECTED_SECRET_MARKER_OMEGA, plus allowWebSearch=false:
	narrowDoc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/section.md", "", "已选安全句子。\n"+strings.Repeat("缓冲段落。", 140)+"\nSYNTHETIC_FAR_OUTSIDE_SELECTION_MARKER_ZETA\n")
	if err != nil {
		t.Fatalf("save narrowDoc: %v", err)
	}
	selPhrase := "已选安全句子。"
	rec.reset()
	turnRes := doPreviewJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/turns", map[string]any{
		"requestId":      "turn-selected-only",
		"text":           "请解释这句话的语法结构",
		"mode":           "CHAT",
		"contextScope":   "selected",
		"allowWebSearch": false,
		"manuscriptSelection": map[string]any{
			"versionId": narrowDoc.VersionID,
			"startByte": 0,
			"endByte":   len(selPhrase),
		},
	})
	if turnRes.Code != http.StatusAccepted {
		t.Fatalf("send turn selected scope status = %d: %s", turnRes.Code, turnRes.Body.String())
	}
	var startedTurn Turn
	_ = json.Unmarshal(turnRes.Body.Bytes(), &startedTurn)
	for time.Now().Before(time.Now().Add(5 * time.Second)) {
		curTurn, tErr := store.getTurn(ctx, proj.ProjectID, startedTurn.TurnID)
		if tErr == nil && curTurn.Status != "RUNNING" {
			if curTurn.Status != "COMPLETED" {
				t.Fatalf("turn status = %s, msg = %s", curTurn.Status, curTurn.Message)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	turnSpecs, turnCfgs := rec.snapshot()
	if len(turnSpecs) != 1 {
		t.Fatalf("expected 1 turn dispatch, got %d", len(turnSpecs))
	}
	if !turnSpecs[0].ExplicitScope || len(turnSpecs[0].WorkspaceFiles) != 0 || len(turnSpecs[0].ReadOnlyMaterials) != 0 {
		t.Fatalf("conversation selected mode must mount 0 unconfirmed sandbox files/materials, got files=%d mats=%d",
			len(turnSpecs[0].WorkspaceFiles), len(turnSpecs[0].ReadOnlyMaterials))
	}
	if turnSpecs[0].AllowWebSearch || turnCfgs[0].AllowWebSearch {
		t.Fatalf("conversation allowWebSearch=false must disable web search, got spec=%v cfg=%v",
			turnSpecs[0].AllowWebSearch, turnCfgs[0].AllowWebSearch)
	}
	for _, forbidden := range []string{
		"UNSELECTED_SECRET_MARKER_OMEGA",
		"SYNTHETIC_OUTSIDE_MARKER_ALPHA",
		"SYNTHETIC_FAR_OUTSIDE_SELECTION_MARKER_ZETA",
	} {
		if strings.Contains(turnSpecs[0].UserPrompt, forbidden) {
			t.Fatalf("synthetic marker %q outside confirmed selection entered conversation TaskSpec!", forbidden)
		}
	}
}
