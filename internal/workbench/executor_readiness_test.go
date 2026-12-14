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
