package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"research-agent/internal/inference"
)

func batch1TestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func batch1TestInferenceClient(t *testing.T) *inference.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client, err := inference.New(inference.Config{BaseURL: srv.URL + "/v1", Model: "stub-model"})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestDeleteGeneratedImageMaterialPreservesGenerationAndRedraw(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "img-del-p1",
		Title:      "Image generation delete resilience",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	mat, _, err := store.saveMaterial(ctx, project.ProjectID, "generated.png", bytes.NewReader(batch1TestPNG(t)))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(createdAtLayout)
	const genID = "gen-task-1"
	const origReqID = "req-gen-1"
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO tasks (project_id, task_id, kind, instruction, revision, status, model_name, created_at, inputs_json)
		VALUES (?, ?, ?, 'Draw figure', 2, 'SUCCEEDED', 'img-model', ?, '[]')
	`, project.ProjectID, genID, imageGenerationTask, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO task_requests (project_id, request_id, task_id, action, expected_revision)
		VALUES (?, ?, ?, ?, 0)
	`, project.ProjectID, origReqID, genID, imageGenerationTask); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO image_generations (project_id, task_id, prompt, size, quality, material_id)
		VALUES (?, ?, 'Draw figure', '1024x1024', 'auto', ?)
	`, project.ProjectID, genID, mat.MaterialID); err != nil {
		t.Fatal(err)
	}

	// Delete the generated material from the project library.
	if err := store.deleteMaterial(ctx, project.ProjectID, mat.MaterialID); err != nil {
		t.Fatalf("deleteMaterial failed: %v", err)
	}

	handler := NewHandler(store, nil, HandlerConfig{
		Model:          batch1TestInferenceClient(t),
		ImageModelName: "img-model",
	})
	base := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID

	// 1. Latest GET /image-generations must still return the SUCCEEDED record with material == nil.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, base+"/image-generations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET latest = %d %s", rec.Code, rec.Body.String())
	}
	var resp imageGenerationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Generation == nil || resp.Generation.GenerationID != genID || resp.Generation.Status != taskSucceeded || resp.Generation.Material != nil {
		t.Fatalf("unexpected latest generation after delete: %+v", resp.Generation)
	}

	// 2. Specific GET /image-generations?generationId=... must return 200.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequestWithContext(ctx, http.MethodGet, base+"/image-generations?generationId="+genID, nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET by id = %d %s", rec2.Code, rec2.Body.String())
	}

	// 3. Idempotent replay with original requestId must succeed (200 OK).
	replayReq := httptest.NewRequestWithContext(ctx, http.MethodPost, base+"/image-generations",
		strings.NewReader(fmt.Sprintf(`{"requestId":%q,"prompt":"Draw figure","size":"1024x1024"}`, origReqID)))
	replayReq.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, replayReq)
	if rec3.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d %s, want 200", rec3.Code, rec3.Body.String())
	}

	// 4. Redraw from original spec (sourceGenerationId) must succeed (202 Accepted).
	redrawReq := httptest.NewRequestWithContext(ctx, http.MethodPost, base+"/image-generations",
		strings.NewReader(fmt.Sprintf(`{"requestId":"req-redraw-1","sourceGenerationId":%q}`, genID)))
	redrawReq.Header.Set("Content-Type", "application/json")
	rec4 := httptest.NewRecorder()
	handler.ServeHTTP(rec4, redrawReq)
	if rec4.Code != http.StatusAccepted {
		t.Fatalf("redraw = %d %s, want 202", rec4.Code, rec4.Body.String())
	}

	// 5. GET /tasks/{taskId}/artifact must return 404 MATERIAL_DELETED without panicking.
	rec5 := httptest.NewRecorder()
	handler.ServeHTTP(rec5, httptest.NewRequestWithContext(ctx, http.MethodGet, base+"/tasks/"+genID+"/artifact", nil))
	if rec5.Code != http.StatusNotFound || !strings.Contains(rec5.Body.String(), "MATERIAL_DELETED") {
		t.Fatalf("artifact download = %d %s, want 404 MATERIAL_DELETED", rec5.Code, rec5.Body.String())
	}
}

func TestDeleteWorkspaceFileGuardsInputsScriptsAndRemoteComparisons(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "ws-guard-p1",
		Title:      "Workspace delete active guards",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(createdAtLayout)

	// 1. Active task referencing versionId in inputs_json.
	mdDoc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "draft.md", "", "# Draft\n")
	if err != nil {
		t.Fatal(err)
	}
	inputsJSON, _ := json.Marshal([]taskInput{{Path: mdDoc.Path, VersionID: mdDoc.VersionID, SHA256: mdDoc.SHA256}})
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO tasks (project_id, task_id, kind, instruction, revision, status, created_at, inputs_json)
		VALUES (?, 'active-input-task', ?, 'Check draft', 1, 'QUEUED', ?, ?)
	`, project.ProjectID, manuscriptCheckTask, now, string(inputsJSON)); err != nil {
		t.Fatal(err)
	}
	if err := store.deleteWorkspaceFile(ctx, project.ProjectID, mdDoc.Path); !errors.Is(err, errWorkspaceFileBusy) {
		t.Fatalf("delete file with active inputs_json task = %v, want errWorkspaceFileBusy", err)
	}

	// 2. Active script_runs referencing script_version_id and input_version_id.
	pyDoc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "analysis.py", "", "print(1)\n")
	if err != nil {
		t.Fatal(err)
	}
	csvDoc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "input.csv", "", "a,b\n1,2\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO script_runs (
			run_id, project_id, request_id, script_path, script_version_id, script_sha256,
			input_path, input_version_id, input_sha256, status, phase, timeout_seconds, created_at
		) VALUES ('sr-guard-1', ?, 'req-sr-1', ?, ?, ?, ?, ?, ?, 'RUNNING', 'executing', 30, ?)
	`, project.ProjectID, pyDoc.Path, pyDoc.VersionID, pyDoc.SHA256, csvDoc.Path, csvDoc.VersionID, csvDoc.SHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := store.deleteWorkspaceFile(ctx, project.ProjectID, pyDoc.Path); !errors.Is(err, errWorkspaceFileBusy) {
		t.Fatalf("delete active script file = %v, want errWorkspaceFileBusy", err)
	}
	if err := store.deleteWorkspaceFile(ctx, project.ProjectID, csvDoc.Path); !errors.Is(err, errWorkspaceFileBusy) {
		t.Fatalf("delete active script input file = %v, want errWorkspaceFileBusy", err)
	}

	// 3. Active remote_comparisons referencing CSV via tasks.inputs_json.
	remoteCSV, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "remote.csv", "", "base,var\n1,2\n")
	if err != nil {
		t.Fatal(err)
	}
	remoteInputs, _ := json.Marshal([]taskInput{{Path: remoteCSV.Path, VersionID: remoteCSV.VersionID, SHA256: remoteCSV.SHA256}})
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO tasks (project_id, task_id, kind, instruction, revision, status, created_at, inputs_json)
		VALUES (?, 'remote-parent-task', ?, 'Compare', 2, 'SUCCEEDED', ?, ?)
	`, project.ProjectID, experimentComparisonTask, now, string(remoteInputs)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO remote_comparisons (
			project_id, task_id, job_id, node_digest, input_sha256, status, started_at
		) VALUES (?, 'remote-parent-task', ?, ?, ?, 'PENDING', ?)
	`, project.ProjectID, strings.Repeat("b", 32), strings.Repeat("c", 64), remoteCSV.SHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := store.deleteWorkspaceFile(ctx, project.ProjectID, remoteCSV.Path); !errors.Is(err, errWorkspaceFileBusy) {
		t.Fatalf("delete file with active remote_comparisons = %v, want errWorkspaceFileBusy", err)
	}
}
