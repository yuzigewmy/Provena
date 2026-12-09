package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"research-agent/internal/literature"
)

type deadlineExceededReader struct{}

func (deadlineExceededReader) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }
func (deadlineExceededReader) Close() error             { return nil }

func TestDynamicHandlerServeHTTPNotBlockedDuringConfigUpdate(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	runScript := filepath.Join(t.TempDir(), "run.sh")
	if err := os.WriteFile(runScript, []byte("#!/usr/bin/env bash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewDynamicHandler(store, nil, HandlerConfig{}, "", runScript)
	dyn := h.(*dynamicHandler)
	initialLit := dyn.config.literature
	if initialLit == nil {
		t.Fatal("expected NewDynamicHandler to pre-initialize shared literature source")
	}

	// Simulate an in-flight update holding updateMu; ServeHTTP must remain completely lock-free.
	dyn.updateMu.Lock()
	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		done <- rec.Code
	}()
	select {
	case code := <-done:
		if code != http.StatusOK {
			dyn.updateMu.Unlock()
			t.Fatalf("health status = %d, want 200", code)
		}
	case <-time.After(1 * time.Second):
		dyn.updateMu.Unlock()
		t.Fatal("ServeHTTP blocked while updateMu was held")
	}
	dyn.updateMu.Unlock()

	// Perform a real config update and verify the literature source is reused.
	_, status, _, msg := dyn.updateModelConfig(ModelConfigInput{
		BaseURL: "https://example.com/v1",
		Model:   "gpt-test",
		APIKey:  "dummy-key-value",
	})
	if status != http.StatusOK {
		t.Fatalf("updateModelConfig status=%d msg=%s", status, msg)
	}
	if dyn.config.literature != initialLit {
		t.Fatal("expected hot reload to reuse existing literature client instance")
	}
}

func TestComputeWorkerReadTimeoutMapsTo408(t *testing.T) {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/jobs/0123456789abcdef0123456789abcdef", deadlineExceededReader{})
	rec := httptest.NewRecorder()
	if _, ok := readComputeSource(rec, req, strings.Repeat("a", 64)); ok {
		t.Fatal("expected readComputeSource to fail on deadline exceeded")
	}
	if rec.Code != http.StatusRequestTimeout {
		t.Fatalf("status = %d, want %d (408); body = %s", rec.Code, http.StatusRequestTimeout, rec.Body.String())
	}

	// Also verify writeBodyError maps os.ErrDeadlineExceeded to 408.
	rec2 := httptest.NewRecorder()
	writeBodyError(rec2, os.ErrDeadlineExceeded)
	if rec2.Code != http.StatusRequestTimeout {
		t.Fatalf("writeBodyError status = %d, want 408", rec2.Code)
	}
}

func TestBackgroundTaskWorkerRecoversFromUnexpectedPanic(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Verify empty Inputs on manuscript_check does not panic.
	if _, err := store.generateTaskResult(context.Background(), nil, "proj-x", Task{
		TaskID: "t-empty-inputs",
		Kind:   manuscriptCheckTask,
	}); err == nil {
		t.Fatal("expected error for manuscriptCheckTask with empty Inputs")
	}

	// Verify ComputeWorker background goroutine recovers from panic in runJob and marks job FAILED.
	worker, err := OpenComputeWorker(t.TempDir(), "test-worker", "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	worker.runJob = func(context.Context, computeJob, string) (computeJob, string, string) {
		panic("simulated compute panic")
	}

	csvBody := []byte("pair,baseline,candidate\n1,0.5,0.8\n")
	digest := computeDigest(csvBody)
	jobID := "0123456789abcdef0123456789abcdef"
	req := httptest.NewRequest(http.MethodPut, computeJobsPath+jobID, bytes.NewReader(csvBody))
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Content-Type", "text/csv")
	req.Header.Set("X-Input-SHA256", digest)
	req.Header.Set("Prefer", "respond-async")
	rec := httptest.NewRecorder()
	worker.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit status = %d, want 202: %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		job, _, err := worker.lookupJob(context.Background(), jobID)
		if err == nil && job.Status == taskFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected panicked async compute job to settle as FAILED, got status=%q err=%v", job.Status, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestProjectArchiveImportSanitizesCitationsAndBoundsArtifacts(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	makeArchiveFile := func(t *testing.T, manifest projectArchiveManifest, objs map[string][]byte) (*os.File, int64) {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "archive-*.zip")
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		mBytes, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		mw, err := zw.Create(projectArchiveManifestName)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = mw.Write(mBytes)
		for digest, data := range objs {
			ow, err := zw.Create("objects/" + digest)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = ow.Write(data)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		return f, info.Size()
	}

	// 1. Citation with malicious javascript: URL and openAccessUrl must be sanitized on import.
	badWorkJSON, _ := json.Marshal(literature.Work{
		DOI:           "10.1000/XYZ",
		Title:         "Sanitized Citation",
		URL:           "javascript:alert(1)",
		OpenAccessURL: "javascript:alert(2)",
		Year:          2025,
	})
	manifest := projectArchiveManifest{
		Version: projectArchiveFormatVersion,
		Project: projectArchiveProjectMeta{
			Title:      "归档清洗测试项目",
			TemplateID: "freeform",
		},
		Citations: []projectArchiveCitation{{
			DOI:        "10.1000/XYZ",
			Metadata:   badWorkJSON,
			VerifiedAt: time.Now().UTC().Format(createdAtLayout),
		}},
	}
	f, sz := makeArchiveFile(t, manifest, nil)
	defer f.Close()
	parsed, err := parseAndVerifyProjectArchive(f, sz)
	if err != nil {
		t.Fatalf("parseAndVerifyProjectArchive: %v", err)
	}
	res, err := store.importProjectArchive(context.Background(), "req-sanitize-1", parsed)
	if err != nil {
		t.Fatalf("importProjectArchive: %v", err)
	}
	var savedMeta string
	if err := store.db.QueryRow(`SELECT metadata_json FROM literature_citations WHERE project_id = ?`, res.Project.ProjectID).Scan(&savedMeta); err != nil {
		t.Fatal(err)
	}
	var savedWork literature.Work
	if err := json.Unmarshal([]byte(savedMeta), &savedWork); err != nil {
		t.Fatal(err)
	}
	if savedWork.URL != "https://doi.org/10.1000/xyz" || savedWork.OpenAccessURL != "" {
		t.Fatalf("expected sanitized URLs, got url=%q oa=%q", savedWork.URL, savedWork.OpenAccessURL)
	}

	// 2. Artifact with NUL byte must be rejected with errInvalidProjectArchive.
	nulBytes := []byte("hello\x00world")
	nulDigest := fmt.Sprintf("%x", sha256.Sum256(nulBytes))
	badManifest := projectArchiveManifest{
		Version: projectArchiveFormatVersion,
		Project: projectArchiveProjectMeta{
			Title:      "含空字节产物项目",
			TemplateID: "freeform",
		},
		Artifacts: []projectArchiveArtifact{{
			RunID:       "r1",
			WorkflowKey: experimentWorkflow,
			StepKey:     "scope",
			Name:        "scope.md",
			SHA256:      nulDigest,
			Size:        int64(len(nulBytes)),
		}},
	}
	f2, sz2 := makeArchiveFile(t, badManifest, map[string][]byte{nulDigest: nulBytes})
	defer f2.Close()
	if _, err := parseAndVerifyProjectArchive(f2, sz2); !errors.Is(err, errInvalidProjectArchive) {
		t.Fatalf("expected errInvalidProjectArchive for NUL artifact, got %v", err)
	}

	// 3. Material declaring size > 64 MiB must be rejected.
	hugeManifest := projectArchiveManifest{
		Version: projectArchiveFormatVersion,
		Project: projectArchiveProjectMeta{
			Title:      "超限资料项目",
			TemplateID: "freeform",
		},
		Materials: []projectArchiveMaterial{{
			Name:   "big.bin",
			SHA256: strings.Repeat("a", 64),
			Size:   maxUploadBytes + 1,
			Kind:   "file",
		}},
	}
	f3, sz3 := makeArchiveFile(t, hugeManifest, nil)
	defer f3.Close()
	if _, err := parseAndVerifyProjectArchive(f3, sz3); !errors.Is(err, errInvalidProjectArchive) {
		t.Fatalf("expected errInvalidProjectArchive for >64MiB material, got %v", err)
	}
}

func TestLatexAssetResolverBoundsAndCappedLogRead(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Test readFileCapped bounds large logs.
	bigLog := filepath.Join(t.TempDir(), "main.log")
	if err := os.WriteFile(bigLog, bytes.Repeat([]byte("L"), 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	capped, err := readFileCapped(bigLog, 512)
	if err != nil || len(capped) != 512 {
		t.Fatalf("readFileCapped len=%d err=%v, want 512", len(capped), err)
	}

	// Test resolver enforces maxLatexBundledAssets.
	if _, _, err := store.createProject(context.Background(), createProjectInput{
		RequestID:  "req-latex-bounds",
		Title:      "LaTeX 资产上限测试",
		TemplateID: "freeform",
	}); err != nil {
		t.Fatal(err)
	}
	resolver := &latexAssetResolver{
		store:  store,
		docDir: ".",
		byKey:  make(map[string]latexBundledAsset),
	}
	for i := range maxLatexBundledAssets + 1 {
		data := []byte(fmt.Sprintf("fake-png-content-%d", i))
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		if err := store.saveObjectBytes(digest, data); err != nil {
			t.Fatal(err)
		}
		mat := Material{
			MaterialID: fmt.Sprintf("m-%03d", i),
			Name:       fmt.Sprintf("fig-%03d.png", i),
			SHA256:     digest,
			Size:       int64(len(data)),
		}
		resolver.materials = append(resolver.materials, mat)
		_, reason, ok := resolver.resolve("material:" + mat.MaterialID)
		if i < maxLatexBundledAssets {
			if !ok {
				t.Fatalf("asset %d unexpectedly rejected: %s", i, reason)
			}
		} else {
			if ok || !strings.Contains(reason, "上限") {
				t.Fatalf("expected asset #%d to hit count bound, got ok=%v reason=%q", i, ok, reason)
			}
		}
	}
}

func TestPreviewZIPStructuredRejectsExcessiveCentralDirectory(t *testing.T) {
	// Fabricate a minimal 22-byte EOCD declaring 10,000 entries without creating 10,000 files.
	eocd := make([]byte, 22)
	binary.LittleEndian.PutUint32(eocd[0:4], 0x06054b50)
	binary.LittleEndian.PutUint16(eocd[8:10], 10000)
	binary.LittleEndian.PutUint16(eocd[10:12], 10000)
	binary.LittleEndian.PutUint32(eocd[12:16], 1024)
	f, err := os.CreateTemp(t.TempDir(), "bomb-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(eocd); err != nil {
		t.Fatal(err)
	}
	if _, err := previewZIPStructured(f); !errors.Is(err, errStructuredPreviewUnsupported) {
		t.Fatalf("expected errStructuredPreviewUnsupported for >5000 EOCD entries, got %v", err)
	}

	// Normal ZIP with archive comment must still preview cleanly.
	f2, err := os.CreateTemp(t.TempDir(), "ok-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	zw := zip.NewWriter(f2)
	_ = zw.SetComment("valid zip comment")
	w, err := zw.Create("notes/readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("hello"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	preview, err := previewZIPStructured(f2)
	if err != nil || preview.TotalEntries != 1 {
		t.Fatalf("normal commented ZIP failed: preview=%+v err=%v", preview, err)
	}
}

func TestProjectCreateReplayChecksReviewOptionsAndArchivePrefixIsolation(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := NewHandler(store, nil, HandlerConfig{})

	// 1. Reject archive-import: prefix on normal project creation.
	reqBody := `{"requestId":"archive-import:spoof","title":"伪造前缀","templateId":"freeform"}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/projects", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for archive-import: prefix, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Replay with same requestId but different ReviewOptions must return 409 conflict.
	firstOpts := projectReviewDefaults{MaxRounds: 3, TargetScore: 8, ReviewPrompt: "关注方法"}
	if _, _, created, err := store.createProjectWithWorkflow(context.Background(), createProjectInput{
		RequestID:     "req-review-replay",
		Title:         "多轮审稿项目",
		TemplateID:    "automatic_review",
		ReviewOptions: &firstOpts,
	}, false, workflowModels{}); err != nil || !created {
		t.Fatalf("first create failed: created=%v err=%v", created, err)
	}
	// Exact replay succeeds.
	if _, _, created, err := store.createProjectWithWorkflow(context.Background(), createProjectInput{
		RequestID:     "req-review-replay",
		Title:         "多轮审稿项目",
		TemplateID:    "automatic_review",
		ReviewOptions: &firstOpts,
	}, false, workflowModels{}); err != nil || created {
		t.Fatalf("exact replay failed: created=%v err=%v", created, err)
	}
	// Changed maxRounds conflicts.
	changedOpts := projectReviewDefaults{MaxRounds: 5, TargetScore: 8, ReviewPrompt: "关注方法"}
	if _, _, _, err := store.createProjectWithWorkflow(context.Background(), createProjectInput{
		RequestID:     "req-review-replay",
		Title:         "多轮审稿项目",
		TemplateID:    "automatic_review",
		ReviewOptions: &changedOpts,
	}, false, workflowModels{}); !errors.Is(err, errRequestConflict) {
		t.Fatalf("expected errRequestConflict on changed ReviewOptions, got %v", err)
	}

	// 3. Archive replay against a project lacking archive.imported receipt must conflict.
	proj, _, err := store.createProject(context.Background(), createProjectInput{
		RequestID:  "archive-import:legacy-collision",
		Title:      "非归档项目",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.replayedArchiveImport(context.Background(), store.db, proj, strings.Repeat("b", 64)); !errors.Is(err, errArchiveImportConflict) {
		t.Fatalf("expected errArchiveImportConflict when archive receipt missing, got %v", err)
	}
}

func TestWordAndDocxCacheBoundedEvictionAndReceiptAtomicity(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	keys := make([]string, 4)
	for i := range 4 {
		sum := sha256.Sum256([]byte(fmt.Sprintf("entry-%d", i)))
		k := hex.EncodeToString(sum[:])
		keys[i] = k
		pdfPath := filepath.Join(dir, k+".pdf")
		jsonPath := filepath.Join(dir, k+".json")
		if err := os.WriteFile(pdfPath, bytes.Repeat([]byte("P"), 1024), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jsonPath, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(time.Duration(i-10) * time.Minute)
		_ = os.Chtimes(pdfPath, ts, ts)
		_ = os.Chtimes(jsonPath, ts, ts)
		// Receipt pointing to entry 0
		if i == 0 {
			rsum := sha256.Sum256([]byte("receipt-0"))
			if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(rsum[:])+".receipt"), []byte(k), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Evict with maxGroups=2: oldest 3 groups must be evicted so 1 existing + 1 incoming <= 2.
	evictOldestManagedCacheGroups(dir, []string{".pdf", ".json"}, "keep-new", 1024, 2, 10<<20, true)
	if _, err := os.Stat(filepath.Join(dir, keys[0]+".pdf")); !os.IsNotExist(err) {
		t.Fatal("expected oldest group 0 to be evicted")
	}
	rsum := sha256.Sum256([]byte("receipt-0"))
	if _, err := os.Stat(filepath.Join(dir, hex.EncodeToString(rsum[:])+".receipt")); !os.IsNotExist(err) {
		t.Fatal("expected receipt pointing to evicted group 0 to be removed")
	}
	if _, err := os.Stat(filepath.Join(dir, keys[3]+".pdf")); err != nil {
		t.Fatalf("expected newest group 3 to be retained, got %v", err)
	}
}

func TestEngineeringPreviewRefreshesWhenCompanionAssetUpdated(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-eng-preview-refresh",
		Title:      "工程预览伴随资源测试",
		TemplateID: engineeringTemplate,
	})
	if err != nil {
		t.Fatal(err)
	}
	htmlFile, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "app/index.html", "", "<!doctype html><script src=\"app.js\"></script>")
	if err != nil {
		t.Fatal(err)
	}
	jsV1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "app/app.js", "", "console.log('v1');")
	if err != nil {
		t.Fatal(err)
	}

	p1, created1, err := store.startEngineeringPreview(ctx, proj.ProjectID, htmlFile.VersionID)
	if err != nil || !created1 {
		t.Fatalf("first startEngineeringPreview: created=%v err=%v", created1, err)
	}
	// Repeat without asset updates should reuse p1.
	p1Again, createdAgain, err := store.startEngineeringPreview(ctx, proj.ProjectID, htmlFile.VersionID)
	if err != nil || createdAgain || p1Again.PreviewID != p1.PreviewID {
		t.Fatalf("expected reuse when nothing changed: created=%v id1=%s id2=%s err=%v", createdAgain, p1.PreviewID, p1Again.PreviewID, err)
	}

	// Update companion JS without modifying index.html.
	jsV2, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "app/app.js", jsV1.SHA256, "console.log('v2');")
	if err != nil {
		t.Fatal(err)
	}
	p2, created2, err := store.startEngineeringPreview(ctx, proj.ProjectID, htmlFile.VersionID)
	if err != nil || !created2 || p2.PreviewID == p1.PreviewID {
		t.Fatalf("expected refreshed previewId after companion JS update: created=%v p1=%s p2=%s err=%v", created2, p1.PreviewID, p2.PreviewID, err)
	}
	foundV2 := false
	for _, a := range p2.Assets {
		if a.RelativePath == "app.js" && a.VersionID == jsV2.VersionID {
			foundV2 = true
		}
	}
	if !foundV2 {
		t.Fatalf("expected refreshed preview assets to include app.js v2 (%s), got %+v", jsV2.VersionID, p2.Assets)
	}
}

func TestSafeSandboxFilenameRejectsWindowsReservedNames(t *testing.T) {
	rejected := []string{"NUL", "nul.csv", "CON.txt", "prn.json", "AUX", "COM1.dat", "com9.csv", "LPT1.txt", "lpt9", "data.", "report. ", "bad "}
	for _, name := range rejected {
		if got := safeSandboxFilename(name); got != "input.dat" {
			t.Errorf("safeSandboxFilename(%q) = %q, want input.dat", name, got)
		}
	}
	accepted := []string{"metrics.csv", "实验数据_2026.xlsx", "console.txt", "nullify.json"}
	for _, name := range accepted {
		if got := safeSandboxFilename(name); got != name {
			t.Errorf("safeSandboxFilename(%q) = %q, want %q", name, got, name)
		}
	}
}

func TestWorkflowFailedEventUsesCustomStepOrder(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-custom-order-fail",
		Title:      "自定义步序失败事件测试",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	customOrder := []string{"scope", "checklist", "plan"}
	run, _, err := store.applyWorkflow(ctx, proj.ProjectID, workflowStart, workflowRequest{
		RequestID: "wf-custom-fail",
		StepOrder: customOrder,
	}, true)
	if err != nil {
		t.Fatalf("applyWorkflow start: %v", err)
	}
	// Mark step 0 succeeded and advance to step 1 ("checklist"), then fail step 1.
	t0, err := store.claimQueuedTask(ctx, proj.ProjectID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, proj.ProjectID, t0, taskSucceeded, "", taskResult{markdown: "# scope\n内容"}); err != nil {
		t.Fatal(err)
	}
	// Continue past checkpoint if needed.
	run, _, err = store.applyWorkflow(ctx, proj.ProjectID, workflowContinue, workflowRequest{
		RequestID:        "wf-custom-continue",
		RunID:            run.RunID,
		ExpectedRevision: run.Revision + 1,
	}, true)
	if err != nil {
		// If step 0 had no checkpoint, step 1 may already be queued.
		_ = err
	}
	t1, err := store.claimQueuedTask(ctx, proj.ProjectID, true)
	if err != nil {
		t.Fatalf("claim step 1: %v", err)
	}
	if err := store.finishTask(ctx, proj.ProjectID, t1, taskFailed, "boom", taskResult{}); err != nil {
		t.Fatal(err)
	}

	var payloadJSON string
	if err := store.db.QueryRowContext(ctx, `SELECT payload_json FROM project_events
		WHERE project_id = ? AND kind = ? ORDER BY seq DESC LIMIT 1`,
		proj.ProjectID, projectEventWorkflowStep).Scan(&payloadJSON); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["stepKey"] != "checklist" {
		t.Fatalf("expected failed step event stepKey=checklist under custom stepOrder, got %#v", payload["stepKey"])
	}
}

func TestProjectMemoryWorkflowStepsAndCitationKeyEvidence(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-memory-p2",
		Title:      "研究记忆准确度测试",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Start experiment-v2 workflow (3 steps: scope, plan, checklist); finish step 0 -> waiting.
	_, _, err = store.applyWorkflow(ctx, proj.ProjectID, workflowStart, workflowRequest{
		RequestID: "wf-mem-1",
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	t0, err := store.claimQueuedTask(ctx, proj.ProjectID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, proj.ProjectID, t0, taskSucceeded, "", taskResult{markdown: "# scope\nok"}); err != nil {
		t.Fatal(err)
	}

	// Add a verified citation and a manuscript referencing it via [@ref-<hash>] (not raw DOI).
	doi := "10.1000/memory-test"
	metaBytes, _ := json.Marshal(literature.Work{DOI: doi, Title: "Memory Paper", Year: 2026})
	if _, err := store.db.ExecContext(ctx, `INSERT INTO literature_citations (project_id, doi, metadata_json, verified_at) VALUES (?, ?, ?, ?)`,
		proj.ProjectID, doi, string(metaBytes), time.Now().UTC().Format(createdAtLayout)); err != nil {
		t.Fatal(err)
	}
	refKey := citationKey(doi)
	if _, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "manuscripts/cited.md", "", "本文引用 [@"+refKey+"] 作为依据。"); err != nil {
		t.Fatal(err)
	}

	// Create a manuscript with an outdated link on v1, then save v2 without any link or citation.
	v1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "manuscripts/outdated.md", "", "旧版正文有链接。")
	if err != nil {
		t.Fatal(err)
	}
	mat, _, err := store.saveMaterial(ctx, proj.ProjectID, "paper.pdf", io.NopCloser(strings.NewReader("%PDF-1.4\n")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO manuscript_pdf_links
		(link_id, project_id, manuscript_version_id, material_id, page, quote, start_byte, end_byte, selected_text)
		VALUES ('lnk-1', ?, ?, ?, 1, 'q', 0, 2, '旧版')`,
		proj.ProjectID, v1.VersionID, mat.MaterialID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "manuscripts/outdated.md", v1.SHA256, "新版正文删掉了证据。"); err != nil {
		t.Fatal(err)
	}

	summary, err := store.projectMemorySummary(ctx, proj.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.LatestWorkflow == nil || summary.LatestWorkflow.TotalSteps != 3 || summary.LatestWorkflow.SucceededSteps != 1 {
		t.Fatalf("unexpected LatestWorkflow steps: %+v (want TotalSteps=3, SucceededSteps=1)", summary.LatestWorkflow)
	}
	missingPaths := make(map[string]bool)
	for _, f := range summary.MissingEvidenceFiles {
		missingPaths[f.Path] = true
	}
	if missingPaths["manuscripts/cited.md"] {
		t.Fatalf("manuscripts/cited.md with [@%s] should NOT be flagged as missing evidence", refKey)
	}
	if !missingPaths["manuscripts/outdated.md"] {
		t.Fatalf("manuscripts/outdated.md (only old version linked) SHOULD be flagged as missing evidence")
	}
}

func TestReviewCitationsSupportMultiCitationBrackets(t *testing.T) {
	sources := []reviewSource{
		{Key: "ref-aaa11111", DOI: "10.1000/a", Title: "Paper A"},
		{Key: "ref-bbb22222", DOI: "10.1000/b", Title: "Paper B"},
	}

	if err := checkWorkflowCitations("已有研究 [@ref-aaa11111; @ref-bbb22222] 与 [@ref-aaa11111;@ref-bbb22222] 均表明有效。", sources, true); err != nil {
		t.Fatalf("checkWorkflowCitations rejected valid multi-citations: %v", err)
	}
	if err := checkWorkflowCitations("无效多引 [@ref-aaa11111; @ref-unknown]。", sources, true); err == nil {
		t.Fatal("expected checkWorkflowCitations to reject unknown key inside multi-citation bracket")
	}
	if err := checkWorkflowCitations("非法缺少前缀 [@ref-aaa11111; ref-bbb22222]。", sources, true); err == nil {
		t.Fatal("expected checkWorkflowCitations to reject missing @ inside multi-citation bracket")
	}

	var out strings.Builder
	appendCitedWorkflowReferences(&out, []string{"对比结果见 [@ref-aaa11111; @ref-bbb22222]。"}, sources)
	refs := out.String()
	if !strings.Contains(refs, "[@ref-aaa11111]") || !strings.Contains(refs, "[@ref-bbb22222]") {
		t.Fatalf("expected both cited sources in bibliography, got:\n%s", refs)
	}
}
