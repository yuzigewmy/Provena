package workbench

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

func TestExecutorV73MigrationRoutingAPIsAndAdversarialWaiver(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()

	// 1. Seed a v72 SQLite database and verify Open upgrades cleanly to v73 with backup compatibility.
	v72Dir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(v72Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", filepath.Join(v72Dir, workspaceDatabase))
	if err != nil {
		t.Fatal(err)
	}
	rawDB.SetMaxOpenConns(1)
	if err := migrate(rawDB, 72); err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(v72Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var userVer int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&userVer); err != nil || userVer != 73 {
		t.Fatalf("expected upgraded schema version 73, got %d (%v)", userVer, err)
	}

	// Prepare fake bundled runtime/ and fake host ~/.cc-switch so tests are 100% hermetic.
	fakeRuntimeDir := filepath.Join(root, "fake-runtime")
	writeRT := func(rel, body string) (string, int64) {
		p := filepath.Join(fakeRuntimeDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		b := []byte(body)
		if err := os.WriteFile(p, b, 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:]), int64(len(b))
	}
	nSHA, nSz := writeRT("node/node.exe", "node-bin")
	clSHA, clSz := writeRT("claude-cli/cli.js", "claude-js")
	cxSHA, cxSz := writeRT("codex-cli/codex.exe", "codex-bin")
	ccSHA, ccSz := writeRT("cc-switch/cc-switch.exe", "ccswitch-bin")
	manifest := executor.RuntimeManifest{
		SchemaVersion: 1,
		GeneratedAt:   "2026-12-09T00:00:00Z",
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		Components: map[string]executor.ManifestComponent{
			executor.ComponentNode:      {ID: "node", Version: "22.20.0", Entry: "node/node.exe", SHA256: nSHA, Bytes: nSz},
			executor.ComponentClaudeCLI: {ID: "claude-cli", Version: "2.1.337", Entry: "claude-cli/cli.js", Runner: "node", SHA256: clSHA, Bytes: clSz},
			executor.ComponentCodexCLI:  {ID: "codex-cli", Version: "0.175.0", Entry: "codex-cli/codex.exe", SHA256: cxSHA, Bytes: cxSz},
			executor.ComponentCCSwitch:  {ID: "cc-switch", Version: "1.2.0", Entry: "cc-switch/cc-switch.exe", SHA256: ccSHA, Bytes: ccSz},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(fakeRuntimeDir, executor.ManifestFilename), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}

	fakeHome := filepath.Join(root, "fake-home")
	store.ConfigureRuntimePaths(fakeRuntimeDir, filepath.Join(root, ".agents"))
	store.SetCCSwitchHostOverrides(fakeHome, filepath.Join(fakeHome, ".cc-switch", "cc-switch.db"))

	handler := NewHandler(store, nil, HandlerConfig{})
	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, reader)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 2. Verify GET /api/v1/executor/status reports runtimeReady=true for all 4 bundled components.
	statusRec := doJSON(http.MethodGet, "/api/v1/executor/status", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/executor/status = %d: %s", statusRec.Code, statusRec.Body)
	}
	var statusPayload struct {
		RuntimeReady bool                  `json:"runtimeReady"`
		Runtime      []publicEngineStatus  `json:"runtime"`
		Routing      []ExecutorRoleBinding `json:"routing"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusPayload); err != nil {
		t.Fatal(err)
	}
	if !statusPayload.RuntimeReady || len(statusPayload.Runtime) != 4 || len(statusPayload.Routing) != 7 {
		t.Fatalf("unexpected executor status payload: %+v", statusPayload)
	}

	// 3. Upsert two heterogeneous CC-Switch profiles via Northbound API.
	isCurrent := true
	claudeProfRec := doJSON(http.MethodPost, "/api/v1/ccswitch/profiles", ccswitch.UpsertProfileInput{
		ID:        "claude-exec-card",
		AppType:   ccswitch.AppClaude,
		Name:      "Claude Sonnet Executor",
		BaseURL:   "https://anthropic-relay.example.com",
		APIKey:    "secret-exec-credential",
		Model:     "claude-sonnet-4-5",
		IsCurrent: &isCurrent,
	})
	if claudeProfRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ccswitch/profiles (claude) = %d: %s", claudeProfRec.Code, claudeProfRec.Body)
	}

	codexProfRec := doJSON(http.MethodPost, "/api/v1/ccswitch/profiles", ccswitch.UpsertProfileInput{
		ID:        "codex-review-card",
		AppType:   ccswitch.AppCodex,
		Name:      "GPT-5.2 Blind Reviewer",
		BaseURL:   "https://openai-relay.example.com/v1",
		APIKey:    "secret-review-credential",
		Model:     "gpt-5.2",
		IsCurrent: &isCurrent,
	})
	if codexProfRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ccswitch/profiles (codex) = %d: %s", codexProfRec.Code, codexProfRec.Body)
	}

	// Verify legacy GET /api/v1/model-connection automatically reflects configured CC-Switch workflow_execute profile.
	mcRec := doJSON(http.MethodGet, "/api/v1/model-connection", nil)
	if mcRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/model-connection = %d: %s", mcRec.Code, mcRec.Body)
	}
	var mcInfo modelConnectionInfo
	if err := json.Unmarshal(mcRec.Body.Bytes(), &mcInfo); err != nil || !mcInfo.Configured || mcInfo.Model != "claude-sonnet-4-5" {
		t.Fatalf("expected legacy model-connection to derive Configured=true from CC-Switch, got %+v (%v)", mcInfo, err)
	}

	// 4. Create project & manuscript version stamped with generator_model = "claude-sonnet-4-5".
	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "v73-routing-proj",
		Title:      "异构盲审与路由矩阵测试项目",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/manuscript.md", "", "# 初稿\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetWorkspaceVersionGeneratorModel(ctx, project.ProjectID, doc.VersionID, "claude-sonnet-4-5"); err != nil {
		t.Fatal(err)
	}

	// Heterogeneous check (claude-sonnet-4-5 vs gpt-5.2) -> 200 OK heterogeneous_verified.
	hetCheck := doJSON(http.MethodPost, "/api/v1/executor/adversarial-check", map[string]any{
		"projectId": project.ProjectID,
		"versionId": doc.VersionID,
		"waive":     false,
	})
	if hetCheck.Code != http.StatusOK {
		t.Fatalf("expected 200 heterogeneous check, got %d: %s", hetCheck.Code, hetCheck.Body)
	}

	// Bind project's blind_review to the SAME model (claude-sonnet-4-5) to test warning + waiver!
	putRouting := doJSON(http.MethodPut, "/api/v1/executor/routing", map[string]any{
		"projectId": project.ProjectID,
		"slots": []UpsertRoutingSlotInput{
			{
				Role:              executor.RoleBlindReview,
				Engine:            executor.EngineClaudeCLI,
				AppType:           ccswitch.AppClaude,
				CCSwitchProfileID: "claude-exec-card",
				MaxTurns:          6,
			},
		},
	})
	if putRouting.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/executor/routing = %d: %s", putRouting.Code, putRouting.Body)
	}

	// Same-model without waiver -> 409 SAME_MODEL_REVIEW_WARNING.
	sameWarn := doJSON(http.MethodPost, "/api/v1/executor/adversarial-check", map[string]any{
		"projectId": project.ProjectID,
		"versionId": doc.VersionID,
		"waive":     false,
	})
	if sameWarn.Code != http.StatusConflict {
		t.Fatalf("expected 409 SAME_MODEL_REVIEW_WARNING, got %d: %s", sameWarn.Code, sameWarn.Body)
	}

	// Same-model WITH explicit waiver -> 200 OK same_model_waived, and record audit receipt in executor_runs.
	sameWaived := doJSON(http.MethodPost, "/api/v1/executor/adversarial-check", map[string]any{
		"projectId": project.ProjectID,
		"versionId": doc.VersionID,
		"waive":     true,
	})
	if sameWaived.Code != http.StatusOK {
		t.Fatalf("expected 200 after explicit waiver, got %d: %s", sameWaived.Code, sameWaived.Body)
	}
	var waivedReport AdversarialCheckReport
	_ = json.Unmarshal(sameWaived.Body.Bytes(), &waivedReport)
	if waivedReport.AdversarialStatus != executor.AdversarialSameModelWaived {
		t.Fatalf("expected adversarialStatus=same_model_waived, got %+v", waivedReport)
	}

	if err := store.RecordExecutorRun(ctx, ExecutorRunReceipt{
		RunID:             "exec_audit_01",
		ProjectID:         project.ProjectID,
		Role:              executor.RoleBlindReview,
		Engine:            executor.EngineClaudeCLI,
		ProfileID:         "claude-exec-card",
		ResolvedModel:     "claude-sonnet-4-5",
		AdversarialStatus: executor.AdversarialSameModelWaived,
		NumTurns:          3,
		GateStatus:        "passed",
	}); err != nil {
		t.Fatalf("RecordExecutorRun failed: %v", err)
	}

	// Verify workspace backup + restore succeeds at schema v73!
	var backupBuf bytes.Buffer
	if err := store.writeWorkspaceBackup(ctx, t.TempDir(), &backupBuf); err != nil {
		t.Fatalf("writeWorkspaceBackup at v73 failed: %v", err)
	}
	zipPath := filepath.Join(root, "v73-backup.zip")
	if err := os.WriteFile(zipPath, backupBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	restoredDir := filepath.Join(root, "restored-v73")
	if err := RestoreWorkspace(ctx, zipPath, restoredDir); err != nil {
		t.Fatalf("RestoreWorkspace at v73 failed: %v", err)
	}
}

func TestBundledRuntimeStatusInCleanNoNodeEnvironment(t *testing.T) {
	realRuntimeDir, err := filepath.Abs(filepath.Join("..", "..", "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(realRuntimeDir, executor.ManifestFilename)); statErr != nil {
		t.Skip("local runtime/ bundle not built; run scripts/bundle-runtime.ps1 to enable")
	}

	// Simulate a clean user machine with empty PATH (no pre-installed Node, npm, claude, codex, or cc-switch).
	t.Setenv("PATH", "")

	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fakeHome := t.TempDir()
	store.ConfigureRuntimePaths(realRuntimeDir, filepath.Join("..", "..", ".agents"))
	store.SetCCSwitchHostOverrides(fakeHome, filepath.Join(fakeHome, ".cc-switch", "cc-switch.db"))

	handler := NewHandler(store, nil, HandlerConfig{})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/api/v1/executor/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/executor/status = %d: %s", rec.Code, rec.Body)
	}
	var payload struct {
		RuntimeReady bool                 `json:"runtimeReady"`
		Runtime      []publicEngineStatus `json:"runtime"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.RuntimeReady || len(payload.Runtime) != 4 {
		t.Fatalf("expected all 4 bundled runtime components ready with empty PATH, got %+v", payload)
	}
	for _, comp := range payload.Runtime {
		if comp.Status != "ready" || comp.Source != "bundled" || comp.Version == "" || comp.SHA256 == "" {
			t.Fatalf("component %s not ready/bundled: %+v", comp.ComponentID, comp)
		}
	}
}
