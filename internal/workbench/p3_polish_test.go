package workbench

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestModelConfigRunScriptErrorRedactsHostPath(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Point runScriptPath at a directory so os.WriteFile/Stat update fails with an *os.PathError containing the host path.
	badDir := t.TempDir()
	h := NewDynamicHandler(store, nil, HandlerConfig{}, "", badDir)
	dyn := h.(*dynamicHandler)
	_, status, code, msg := dyn.updateModelConfig(ModelConfigInput{
		BaseURL: "https://example.com/v1",
		Model:   "gpt-test",
		APIKey:  "dummy-cred-value",
	})
	if status != http.StatusInternalServerError || code != "RUN_SCRIPT_UPDATE_FAILED" {
		t.Fatalf("status=%d code=%s msg=%s", status, code, msg)
	}
	if strings.Contains(msg, badDir) || strings.Contains(msg, `\`) || strings.Contains(msg, "/") {
		t.Fatalf("error message leaked host path: %q", msg)
	}
}

func TestPatchAndListProjectsIncludeReviewOptions(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	opts := projectReviewDefaults{MaxRounds: 6, TargetScore: 9, ReviewPrompt: "严格审查方法"}
	proj, _, created, err := store.createProjectWithWorkflow(ctx, createProjectInput{
		RequestID:     "req-p3-review-opts",
		Title:         "自动审稿属性回显",
		TemplateID:    "automatic_review",
		ReviewOptions: &opts,
	}, false, workflowModels{})
	if err != nil || !created {
		t.Fatalf("createProjectWithWorkflow: created=%v err=%v", created, err)
	}

	listed, err := store.listProjects(ctx, projectCursor{}, 20, projectReady, "")
	if err != nil || len(listed) != 1 {
		t.Fatalf("listProjects: len=%d err=%v", len(listed), err)
	}
	if listed[0].ReviewOptions != opts {
		t.Fatalf("listProjects ReviewOptions = %+v, want %+v", listed[0].ReviewOptions, opts)
	}

	patched, err := store.patchProject(ctx, proj.ProjectID, patchProjectInput{
		RequestID:        "req-p3-patch-1",
		ExpectedRevision: proj.Revision,
		DisplayName:      projectPatchField{NullString: sql.NullString{String: "别名", Valid: true}},
	})
	if err != nil {
		t.Fatalf("patchProject: %v", err)
	}
	if patched.ReviewOptions != opts {
		t.Fatalf("patchProject ReviewOptions = %+v, want %+v", patched.ReviewOptions, opts)
	}
	// Replay patch must also preserve ReviewOptions.
	replayed, err := store.patchProject(ctx, proj.ProjectID, patchProjectInput{
		RequestID:        "req-p3-patch-1",
		ExpectedRevision: proj.Revision,
		DisplayName:      projectPatchField{NullString: sql.NullString{String: "别名", Valid: true}},
	})
	if err != nil {
		t.Fatalf("patchProject replay: %v", err)
	}
	if replayed.ReviewOptions != opts {
		t.Fatalf("patchProject replay ReviewOptions = %+v, want %+v", replayed.ReviewOptions, opts)
	}
}

func TestProjectDeletePreviewIncludesScriptAndLatexBytes(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-del-preview-bytes",
		Title:      "删除预览字节统计",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", "", "# Title\nBody")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(createdAtLayout)
	scriptDigest := strings.Repeat("1", 64)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO script_runs
		(run_id, project_id, request_id, script_version_id, script_path, script_sha256, timeout_seconds, status, phase, created_at)
		VALUES ('sr-1', ?, 'sr-req-1', ?, 'paper/main.md', ?, 10, 'SUCCEEDED', 'done', ?)`,
		proj.ProjectID, doc.VersionID, doc.SHA256, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO script_run_artifacts (run_id, name, sha256, size) VALUES ('sr-1', 'out.csv', ?, 1234)`, scriptDigest); err != nil {
		t.Fatal(err)
	}
	pdfDigest := strings.Repeat("2", 64)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO latex_pdf_artifacts
		(artifact_id, project_id, source_version_id, source_path, source_sha256, preset, pdf_filename, pdf_sha256, pdf_size, created_at)
		VALUES ('lpdf-1', ?, ?, 'paper/main.md', ?, 'zh_article', 'main.pdf', ?, 5678, ?)`,
		proj.ProjectID, doc.VersionID, doc.SHA256, pdfDigest, now); err != nil {
		t.Fatal(err)
	}

	preview, err := store.projectDeletePreview(ctx, proj.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	want := int64(doc.Size + 1234 + 5678)
	if preview.TotalBytes != want {
		t.Fatalf("TotalBytes = %d, want %d (workspace=%d + script=1234 + latex=5678)", preview.TotalBytes, want, doc.Size)
	}
}

func TestArchiveImportFailureCleansUpNewObjects(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	objBytes := []byte("orphan-candidate-content")
	objDigest := fmt.Sprintf("%x", sha256.Sum256(objBytes))
	// Build a valid archive whose artifact references an unknown workflow step so import fails in DB tx after publishing objects.
	manifest := projectArchiveManifest{
		Version: projectArchiveFormatVersion,
		Project: projectArchiveProjectMeta{
			Title:      "失败清理对象测试",
			TemplateID: "freeform",
		},
		Artifacts: []projectArchiveArtifact{{
			RunID:       "r1",
			WorkflowKey: experimentWorkflow,
			StepKey:     "nonexistent_step_key",
			Name:        "bad.md",
			SHA256:      objDigest,
			Size:        int64(len(objBytes)),
		}},
	}
	f, err := os.CreateTemp(t.TempDir(), "fail-import-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	mb, _ := json.Marshal(manifest)
	mw, _ := zw.Create(projectArchiveManifestName)
	_, _ = mw.Write(mb)
	ow, _ := zw.Create("objects/" + objDigest)
	_, _ = ow.Write(objBytes)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	info, _ := f.Stat()
	parsed, err := parseAndVerifyProjectArchive(f, info.Size())
	if err != nil {
		t.Fatalf("parseAndVerifyProjectArchive: %v", err)
	}
	if _, err := store.importProjectArchive(context.Background(), "req-fail-cleanup", parsed); err == nil {
		t.Fatal("expected importProjectArchive to fail on unknown step key")
	}
	if _, err := os.Stat(store.materialObject(objDigest)); !os.IsNotExist(err) {
		t.Fatalf("expected newly published orphan object %s to be cleaned up after failed import", objDigest)
	}
}

func TestUndoEditHistoryReturns413OnOversizedBody(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := NewHandler(store, nil, HandlerConfig{})

	oversized := `{"force":false,"pad":"` + strings.Repeat("a", 16<<10) + `"}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/projects/p1/edit-history/e1/undo", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body = %s", rec.Code, rec.Body.String())
	}
}
