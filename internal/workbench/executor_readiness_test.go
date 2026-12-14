package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

func writeFakeCLIBinary(t *testing.T, dir, name, versionOut string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, name+".cmd")
		if err := os.WriteFile(p, []byte("@echo off\r\necho "+versionOut+"\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+versionOut+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecutorReadinessMatchesDispatch(t *testing.T) {
	ctx := t.Context()
	emptyHome := t.TempDir()
	emptyRuntime := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("PROVENA_RUNTIME_DIR", emptyRuntime)
	t.Setenv("PROVENA_ALLOW_HOST_CLI_FALLBACK", "0")
	t.Setenv("PROVENA_CLAUDE_BIN", "")
	t.Setenv("PROVENA_CODEX_BIN", "")

	store, bridge, handler, _ := newTestV12Workbench(t)

	type readinessEntry struct {
		Prerequisites     []string            `json:"prerequisites"`
		Dispatchable      bool                `json:"dispatchable"`
		Verification      string              `json:"verification"`
		ResolvedProfileID string              `json:"resolvedProfileId"`
		Engine            executor.EngineKind `json:"engine"`
		Model             string              `json:"model"`
	}
	type statusPayload struct {
		ConfiguredProfiles   int                             `json:"configuredProfiles"`
		DispatchableProfiles int                             `json:"dispatchableProfiles"`
		TotalProfiles        int                             `json:"totalProfiles"`
		RoleReadiness        map[executor.Role]readinessEntry `json:"roleReadiness"`
		ProfileReadiness     map[string]readinessEntry        `json:"profileReadiness"`
	}

	getStatus := func(projectID string) (statusPayload, string) {
		t.Helper()
		route := "/api/v1/executor/status"
		if projectID != "" {
			route += "?projectId=" + projectID
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, v12Req(http.MethodGet, route, ""))
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", route, res.Code, res.Body.String())
		}
		var out statusPayload
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out, res.Body.String()
	}

	// 1. Empty HOME + empty runtime with 2 seeded OAuth profiles -> 0 dispatchable.
	stEmpty, rawEmpty := getStatus("")
	if stEmpty.DispatchableProfiles != 0 {
		t.Fatalf("expected 0 dispatchable profiles in empty env, got %d (%+v)", stEmpty.DispatchableProfiles, stEmpty.ProfileReadiness)
	}
	if len(stEmpty.RoleReadiness) == 0 || len(stEmpty.ProfileReadiness) == 0 {
		t.Fatalf("expected roleReadiness and profileReadiness populated, got %s", rawEmpty)
	}
	for key, pr := range stEmpty.ProfileReadiness {
		if pr.Dispatchable {
			t.Fatalf("expected profile %s not dispatchable in empty env, got %+v", key, pr)
		}
	}
	claudeOAuthPR, ok := stEmpty.ProfileReadiness["claude:claude-oauth"]
	if !ok || !slices.Contains(claudeOAuthPR.Prerequisites, "missing_login") || !slices.Contains(claudeOAuthPR.Prerequisites, "missing_cli") {
		t.Fatalf("expected claude-oauth missing_login + missing_cli, got %+v", claudeOAuthPR)
	}
	for role, rr := range stEmpty.RoleReadiness {
		if rr.Dispatchable {
			t.Fatalf("expected role %s not dispatchable, got %+v", role, rr)
		}
		if bridge.HasConfiguredRoute(ctx, "", role) {
			t.Fatalf("HasConfiguredRoute(%s) must match roleReadiness.Dispatchable=false", role)
		}
	}
	if _, err := bridge.ResolveDispatch(ctx, executor.TaskSpec{Role: executor.RoleWorkflowExecute}); err == nil {
		t.Fatal("expected ResolveDispatch to fail in empty env with unauthenticated OAuth seeds")
	}
	if _, err := bridge.ResolveDispatch(ctx, executor.TaskSpec{
		Role:            executor.RoleWorkflowExecute,
		ProfileOverride: "claude-oauth",
	}); err == nil {
		t.Fatal("expected explicit unauthenticated OAuth ProfileOverride to fail ResolveDispatch")
	}

	// Save-only project creation & local check still succeed without any model credentials.
	resSaveOnly := httptest.NewRecorder()
	handler.ServeHTTP(resSaveOnly, v12Req(http.MethodPost, projectsPath, `{"requestId":"r1-save-only","title":"无模型本地项目","templateId":"paper","startMode":"save_only"}`))
	if resSaveOnly.Code != http.StatusCreated {
		t.Fatalf("expected save_only project creation to succeed without model, got %d: %s", resSaveOnly.Code, resSaveOnly.Body.String())
	}
	var localProj Project
	if err := json.Unmarshal(resSaveOnly.Body.Bytes(), &localProj); err != nil {
		t.Fatal(err)
	}
	resStartWF := httptest.NewRecorder()
	handler.ServeHTTP(resStartWF, v12Req(http.MethodPost, projectsPath, `{"requestId":"r1-start-wf","title":"无模型启动工作流","templateId":"paper","startMode":"start_workflow"}`))
	if resStartWF.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected start_workflow without dispatchable model to return 503, got %d: %s", resStartWF.Code, resStartWF.Body.String())
	}

	// 2. Single CLI (codex only) + single API-key profile -> dispatchable without requiring claude CLI.
	binDir := t.TempDir()
	fakeCodex := writeFakeCLIBinary(t, binDir, "codex", "codex-cli 0.42.0")
	t.Setenv("PROVENA_CODEX_BIN", fakeCodex)

	const secretKey = "test-token-r1-codex-secret-9988"
	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "single-codex",
		AppType:  ccswitch.AppCodex,
		Name:     "Single Codex Key",
		BaseURL:  "http://127.0.0.1:19999/v1",
		APIKey:   secretKey,
		Model:    "gpt-5.3-codex",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}

	stSingle, rawSingle := getStatus("")
	if strings.Contains(rawSingle, secretKey) {
		t.Fatalf("executor status leaked raw API key: %s", rawSingle)
	}
	if stSingle.DispatchableProfiles != 1 {
		t.Fatalf("expected 1 dispatchable profile, got %d (%+v)", stSingle.DispatchableProfiles, stSingle.ProfileReadiness)
	}
	wfReady := stSingle.RoleReadiness[executor.RoleWorkflowExecute]
	if !wfReady.Dispatchable || wfReady.Engine != executor.EngineCodexCLI ||
		wfReady.ResolvedProfileID != "single-codex" || wfReady.Model != "gpt-5.3-codex" || len(wfReady.Prerequisites) != 0 {
		t.Fatalf("expected workflow_execute auto-fallback to single-codex, got %+v", wfReady)
	}
	cfg, err := bridge.ResolveDispatch(ctx, executor.TaskSpec{Role: executor.RoleWorkflowExecute})
	if err != nil {
		t.Fatalf("expected ResolveDispatch to succeed with single codex engine: %v", err)
	}
	if cfg.Engine != wfReady.Engine || cfg.ProfileID != wfReady.ResolvedProfileID || cfg.Model != wfReady.Model {
		t.Fatalf("ResolveDispatch (%+v) diverged from roleReadiness (%+v)", cfg, wfReady)
	}

	// 3. Explicit project override to unauthenticated OAuth or missing-CLI Claude profile must NOT silently pass.
	if err := store.upsertRoleRoutes(ctx, localProj.ProjectID, []ccswitch.RoleRoute{{
		Role:      executor.RoleWorkflowExecute,
		Engine:    executor.EngineClaudeCLI,
		ProfileID: "claude-oauth",
		MaxTurns:  12,
	}}); err != nil {
		t.Fatal(err)
	}
	stProjOAuth, _ := getStatus(localProj.ProjectID)
	projOAuthWF := stProjOAuth.RoleReadiness[executor.RoleWorkflowExecute]
	if projOAuthWF.Dispatchable || !slices.Contains(projOAuthWF.Prerequisites, "missing_login") {
		t.Fatalf("expected explicit unauthenticated OAuth project route to fail with missing_login, got %+v", projOAuthWF)
	}
	if bridge.HasConfiguredRoute(ctx, localProj.ProjectID, executor.RoleWorkflowExecute) {
		t.Fatal("expected HasConfiguredRoute=false for explicit unauthenticated OAuth project route")
	}
	if _, err := bridge.ResolveDispatch(ctx, executor.TaskSpec{
		ProjectID: localProj.ProjectID,
		Role:      executor.RoleWorkflowExecute,
	}); err == nil {
		t.Fatal("expected ResolveDispatch to fail for explicit unauthenticated OAuth project route")
	}

	// Explicit project override to API-key Claude profile when claude CLI is missing -> missing_cli.
	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "claude-no-cli",
		AppType:  ccswitch.AppClaude,
		Name:     "Claude Without Binary",
		BaseURL:  "http://127.0.0.1:19998",
		APIKey:   "test-token-ant-no-cli-7766",
		Model:    "claude-sonnet-4-6",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.upsertRoleRoutes(ctx, localProj.ProjectID, []ccswitch.RoleRoute{{
		Role:      executor.RoleWorkflowExecute,
		Engine:    executor.EngineClaudeCLI,
		ProfileID: "claude-no-cli",
		MaxTurns:  12,
	}}); err != nil {
		t.Fatal(err)
	}
	stProjNoCLI, _ := getStatus(localProj.ProjectID)
	projNoCLIWF := stProjNoCLI.RoleReadiness[executor.RoleWorkflowExecute]
	if projNoCLIWF.Dispatchable || projNoCLIWF.ResolvedProfileID != "claude-no-cli" ||
		!slices.Contains(projNoCLIWF.Prerequisites, "missing_cli") {
		t.Fatalf("expected missing_cli on explicit claude-no-cli override, got %+v", projNoCLIWF)
	}
	if bridge.HasConfiguredRoute(ctx, localProj.ProjectID, executor.RoleWorkflowExecute) {
		t.Fatal("expected HasConfiguredRoute=false when selected profile's CLI binary is missing")
	}
}

func TestExecutorReadinessProjectOverride(t *testing.T) {
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PROVENA_RUNTIME_DIR", t.TempDir())
	t.Setenv("PROVENA_ALLOW_HOST_CLI_FALLBACK", "0")

	binDir := t.TempDir()
	fakeClaude := writeFakeCLIBinary(t, binDir, "claude", "claude-code 1.2.3")
	fakeCodex := writeFakeCLIBinary(t, binDir, "codex", "codex-cli 0.42.0")
	t.Setenv("PROVENA_CLAUDE_BIN", fakeClaude)
	t.Setenv("PROVENA_CODEX_BIN", fakeCodex)

	store, bridge, handler, _ := newTestV12Workbench(t)

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "r3-proj-override",
		Title:      "按需角色接入不覆盖盲审策略",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "codex-blind-reviewer",
		AppType:  ccswitch.AppCodex,
		Name:     "Codex Blind Reviewer",
		BaseURL:  "http://127.0.0.1:19881/v1",
		APIKey:   "test-token-r3-codex-review-1122",
		Model:    "gpt-5.2-pro",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.upsertRoleRoutes(ctx, proj.ProjectID, []ccswitch.RoleRoute{
		{
			Role:              executor.RoleBlindReview,
			Engine:            executor.EngineCodexCLI,
			ProfileID:         "codex-blind-reviewer",
			MaxTurns:          9,
			AllowWebSearch:    false,
			EnablePeerMCP:     false,
			AdversarialPolicy: "block_same_model",
		},
		{
			Role:           executor.RoleWorkflowExecute,
			Engine:         executor.EngineClaudeCLI,
			ProfileID:      "claude-oauth",
			MaxTurns:       16,
			AllowWebSearch: true,
			EnablePeerMCP:  true,
		},
	}); err != nil {
		t.Fatal(err)
	}

	if bridge.HasConfiguredRoute(ctx, proj.ProjectID, executor.RoleWorkflowExecute) {
		t.Fatal("expected workflow_execute initially unready before connecting Claude profile")
	}
	if !bridge.HasConfiguredRoute(ctx, proj.ProjectID, executor.RoleBlindReview) {
		t.Fatal("expected blind_review initially ready")
	}

	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "claude-writer",
		AppType:  ccswitch.AppClaude,
		Name:     "Claude Writer",
		BaseURL:  "http://127.0.0.1:19882",
		APIKey:   "test-token-r3-claude-writer-3344",
		Model:    "claude-sonnet-4-6",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}

	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, v12Req(http.MethodGet, "/api/v1/executor/routing?projectId="+proj.ProjectID, ""))
	if getRes.Code != http.StatusOK {
		t.Fatalf("GET routing = %d: %s", getRes.Code, getRes.Body.String())
	}
	var before struct {
		Routes []ccswitch.RoleRoute `json:"routes"`
	}
	if err := json.Unmarshal(getRes.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}
	beforeByRole := make(map[executor.Role]ccswitch.RoleRoute, len(before.Routes))
	var savePayload []map[string]any
	for _, rt := range before.Routes {
		beforeByRole[rt.Role] = rt
		entry := map[string]any{
			"role":           rt.Role,
			"engine":         rt.Engine,
			"profileId":      rt.ProfileID,
			"maxTurns":       rt.MaxTurns,
			"allowWebSearch": rt.AllowWebSearch,
			"enablePeerMcp":  rt.EnablePeerMCP,
		}
		if rt.Role == executor.RoleWorkflowExecute {
			entry["engine"] = executor.EngineClaudeCLI
			entry["profileId"] = "claude-writer"
		}
		savePayload = append(savePayload, entry)
	}
	putBytes, _ := json.Marshal(map[string]any{
		"scope":  proj.ProjectID,
		"routes": savePayload,
	})
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, v12Req(http.MethodPut, "/api/v1/executor/routing", string(putBytes)))
	if putRes.Code != http.StatusOK {
		t.Fatalf("PUT routing = %d: %s", putRes.Code, putRes.Body.String())
	}

	stRes := httptest.NewRecorder()
	handler.ServeHTTP(stRes, v12Req(http.MethodGet, "/api/v1/executor/status?projectId="+proj.ProjectID, ""))
	if stRes.Code != http.StatusOK {
		t.Fatalf("GET status = %d: %s", stRes.Code, stRes.Body.String())
	}
	var stOut struct {
		Routes        []ccswitch.RoleRoute            `json:"routes"`
		RoleReadiness map[executor.Role]roleReadiness `json:"roleReadiness"`
	}
	if err := json.Unmarshal(stRes.Body.Bytes(), &stOut); err != nil {
		t.Fatal(err)
	}
	wfRR := stOut.RoleReadiness[executor.RoleWorkflowExecute]
	if !wfRR.Dispatchable || wfRR.Engine != executor.EngineClaudeCLI || wfRR.ResolvedProfileID != "claude-writer" || wfRR.Model != "claude-sonnet-4-6" {
		t.Fatalf("expected workflow_execute dispatchable on claude-writer, got %+v", wfRR)
	}
	dispWF, err := bridge.ResolveDispatch(ctx, executor.TaskSpec{
		ProjectID: proj.ProjectID,
		Role:      executor.RoleWorkflowExecute,
	})
	if err != nil || dispWF.Engine != wfRR.Engine || dispWF.ProfileID != wfRR.ResolvedProfileID || dispWF.Model != wfRR.Model {
		t.Fatalf("ResolveDispatch(workflow_execute) mismatch: disp=%+v rr=%+v err=%v", dispWF, wfRR, err)
	}

	for _, rt := range stOut.Routes {
		if rt.Role == executor.RoleWorkflowExecute {
			if rt.Engine != executor.EngineClaudeCLI || rt.ProfileID != "claude-writer" || rt.MaxTurns != 16 {
				t.Fatalf("unexpected updated workflow_execute route: %+v", rt)
			}
			continue
		}
		orig := beforeByRole[rt.Role]
		if rt.Engine != orig.Engine || rt.ProfileID != orig.ProfileID || rt.MaxTurns != orig.MaxTurns ||
			rt.AllowWebSearch != orig.AllowWebSearch || rt.EnablePeerMCP != orig.EnablePeerMCP ||
			rt.AdversarialPolicy != orig.AdversarialPolicy {
			t.Fatalf("role %s was unintentionally altered: got %+v, want %+v", rt.Role, rt, orig)
		}
	}
}
