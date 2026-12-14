package workbench

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func percentileDurationMs(samples []time.Duration, pct int) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := (len(sorted)*pct + 99) / 100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx].Microseconds()) / 1000.0
}

func TestQ1PaperCheckAndOverviewBudgets(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := NewHandler(store, nil, HandlerConfig{})

	callJSON := func(method, route, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+route, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d (want %d): %s", method, route, res.Code, want, res.Body.String())
		}
		return res
	}

	proj, _, err := store.createProject(ctx, createProjectInput{RequestID: "q1-perf", Title: "Q1 预算与边界回归", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}

	csvDoc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/paired.csv", "", "baseline,variant\n10,12\n8,11\n12,13\n")
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       proj.ProjectID,
		RequestID:       "q1-pair",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "Q1 配对指标对比",
		InputVersionIDs: []string{csvDoc.VersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        proj.ProjectID,
		TaskID:           task.TaskID,
		RequestID:        "q1-pair-confirm",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.claimQueuedTask(ctx, proj.ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	compRes, err := store.runExperimentComparison(ctx, proj.ProjectID, claimed.Inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, proj.ProjectID, claimed, taskSucceeded, "", compRes); err != nil {
		t.Fatal(err)
	}

	// 1. Boundary regression: 1 paired comparison link & 100 paired comparison links (never truncating records)
	for _, linkCount := range []int{1, 100} {
		var sb strings.Builder
		sb.WriteString("# 边界关联测试\n\n## 实验结果\n\n")
		type span struct{ start, end int }
		spans := make([]span, 0, linkCount)
		for i := 0; i < linkCount; i++ {
			line := fmt.Sprintf("第 %03d 组干预方案均值为 12 分钟。\n", i+1)
			st := sb.Len()
			sb.WriteString(line)
			spans = append(spans, span{st, st + len(line) - 1})
		}
		doc, sErr := store.saveWorkspaceDocument(ctx, proj.ProjectID, fmt.Sprintf("paper/links-%d.md", linkCount), "", sb.String())
		if sErr != nil {
			t.Fatal(sErr)
		}
		linkURL := fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, proj.ProjectID, doc.VersionID)
		for _, sp := range spans {
			callJSON(http.MethodPost, linkURL,
				fmt.Sprintf(`{"taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`, task.TaskID, sp.start, sp.end),
				http.StatusCreated)
		}
		checkRes := callJSON(http.MethodPost,
			fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, doc.VersionID),
			`{"stage":"final"}`, http.StatusOK)
		var parsed struct {
			EvidenceReview struct {
				Linked   int `json:"linked"`
				Compared int `json:"compared"`
			} `json:"evidenceReview"`
		}
		if err := json.Unmarshal(checkRes.Body.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.EvidenceReview.Linked != linkCount || parsed.EvidenceReview.Compared != linkCount {
			t.Fatalf("linkCount=%d: got linked=%d compared=%d", linkCount, parsed.EvidenceReview.Linked, parsed.EvidenceReview.Compared)
		}
	}

	// 2. Boundary regression: 5 MiB (maxWorkspaceText) manuscript check
	const fiveMiB = maxWorkspaceText
	header5M := "# 五兆边界稿件\n\n## 引言\n\n"
	lineChunk := "这是用于验证五兆字节上限边界的实验观测记录段落内容。\n"
	var sb5M strings.Builder
	sb5M.Grow(fiveMiB)
	sb5M.WriteString(header5M)
	for sb5M.Len()+len(lineChunk) <= fiveMiB {
		sb5M.WriteString(lineChunk)
	}
	if rem := fiveMiB - sb5M.Len(); rem > 0 {
		sb5M.WriteString(strings.Repeat("a", rem-1))
		sb5M.WriteByte('\n')
	}
	if sb5M.Len() != fiveMiB {
		t.Fatalf("expected exact 5 MiB (%d), got %d", fiveMiB, sb5M.Len())
	}
	doc5M, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/boundary-5mib.md", "", sb5M.String())
	if err != nil {
		t.Fatal(err)
	}
	callJSON(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, doc5M.VersionID),
		`{"stage":"final"}`, http.StatusOK)

	// 3. Quality budget benchmark: 100 KiB manuscript + 20 paired comparison links (5 warmups + 30 serial runs, P95 <= 500 ms)
	const target100KiB = 100 * 1024
	var sb100K strings.Builder
	sb100K.Grow(target100KiB + 512)
	sb100K.WriteString("# 百千字节终稿检查基准测试\n\n## 摘要\n\n本研究评估绿地微更新干预效果。\n\n## 结果\n\n")
	type byteSpan struct{ start, end int }
	spans20 := make([]byteSpan, 0, 20)
	for i := 0; i < 20; i++ {
		claim := fmt.Sprintf("指标段落 %02d：干预组周均停留时长达到 12 分钟（样本对照完整）。\n", i+1)
		st := sb100K.Len()
		sb100K.WriteString(claim)
		spans20 = append(spans20, byteSpan{st, st + len(claim) - 1})
	}
	sb100K.WriteString("\n## 方法与讨论\n\n")
	filler := "在固定观测窗口内，各校园样点按统一时段记录停留时长与步行流量，并保留原始观测哈希以供复现核查。\n"
	for sb100K.Len()+len(filler) < target100KiB {
		sb100K.WriteString(filler)
	}
	sb100K.WriteString("\n## 致谢与披露\n\n本文未使用生成式 AI 代写实验数据。\n")
	doc100K, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/bench-100kib.md", "", sb100K.String())
	if err != nil {
		t.Fatal(err)
	}
	link100KURL := fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, proj.ProjectID, doc100K.VersionID)
	for _, sp := range spans20 {
		callJSON(http.MethodPost, link100KURL,
			fmt.Sprintf(`{"taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`, task.TaskID, sp.start, sp.end),
			http.StatusCreated)
	}

	check100KURL := fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, doc100K.VersionID)
	for i := 0; i < 5; i++ {
		callJSON(http.MethodPost, check100KURL, `{"stage":"final"}`, http.StatusOK)
	}
	checkSamples := make([]time.Duration, 0, 30)
	for i := 0; i < 30; i++ {
		t0 := time.Now()
		callJSON(http.MethodPost, check100KURL, `{"stage":"final"}`, http.StatusOK)
		checkSamples = append(checkSamples, time.Since(t0))
	}
	checkP50 := percentileDurationMs(checkSamples, 50)
	checkP95 := percentileDurationMs(checkSamples, 95)
	checkMax := percentileDurationMs(checkSamples, 100)
	t.Logf("Q1 100KiB+20links final check (5 warmup + 30 serial): size=%dB P50=%.2fms P95=%.2fms max=%.2fms (budget P95<=500ms)",
		doc100K.Size, checkP50, checkP95, checkMax)
	if checkP95 > 500.0 {
		t.Fatalf("100KiB+20links final check P95 %.2fms exceeded 500ms budget", checkP95)
	}

	// Overview memory-summary (with nextAction computation): 5 warmups + 30 serial runs, P95 <= 1000 ms
	overviewURL := fmt.Sprintf("%s/%s/memory-summary", projectsPath, proj.ProjectID)
	for i := 0; i < 5; i++ {
		callJSON(http.MethodGet, overviewURL, "", http.StatusOK)
	}
	overviewSamples := make([]time.Duration, 0, 30)
	for i := 0; i < 30; i++ {
		t0 := time.Now()
		res := callJSON(http.MethodGet, overviewURL, "", http.StatusOK)
		overviewSamples = append(overviewSamples, time.Since(t0))
		if i == 0 && !strings.Contains(res.Body.String(), `"nextAction"`) {
			t.Fatalf("expected actionable nextAction in overview response: %s", res.Body.String())
		}
	}
	ovP50 := percentileDurationMs(overviewSamples, 50)
	ovP95 := percentileDurationMs(overviewSamples, 95)
	ovMax := percentileDurationMs(overviewSamples, 100)
	t.Logf("Q1 overview memory-summary+nextAction (5 warmup + 30 serial): P50=%.2fms P95=%.2fms max=%.2fms (budget P95<=1000ms)",
		ovP50, ovP95, ovMax)
	if ovP95 > 1000.0 {
		t.Fatalf("overview memory-summary P95 %.2fms exceeded 1000ms budget", ovP95)
	}
}

func TestQ1UpgradeRestoreAndZeroToleranceInvariants(t *testing.T) {
	ctx := t.Context()
	sourceRoot := t.TempDir()
	dataDir := filepath.Join(sourceRoot, "workspace-data")

	// Place a synthetic isolated credential outside workspace objects (.provena/cc-switch) to verify backup ZIP never packs credentials.
	ccDir := filepath.Join(sourceRoot, ".provena", "cc-switch")
	if err := os.MkdirAll(ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const syntheticIsolatedToken = "test-token-isolated-ccswitch-never-in-backup-9081"
	if err := os.WriteFile(filepath.Join(ccDir, "profiles.json"), []byte(`{"token":"`+syntheticIsolatedToken+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := store.createProject(ctx, createProjectInput{RequestID: "q1-upg", Title: "v73 升级与异目录恢复核查", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	otherProj, _, err := store.createProject(ctx, createProjectInput{RequestID: "q1-other", Title: "隔离项目", TemplateID: "freeform"})
	if err != nil {
		t.Fatal(err)
	}

	csvDoc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/sample.csv", "", "baseline,variant\n9,12\n11,12\n")
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       proj.ProjectID,
		RequestID:       "q1-upg-pair",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "升级前配对任务",
		InputVersionIDs: []string{csvDoc.VersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate request replay idempotency: repeating confirm with same requestId returns identical receipt without double-queuing
	confirmed1, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        proj.ProjectID,
		TaskID:           task.TaskID,
		RequestID:        "q1-upg-confirm",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	confirmed2, replayedCreated, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        proj.ProjectID,
		TaskID:           task.TaskID,
		RequestID:        "q1-upg-confirm",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false)
	if err != nil || replayedCreated || confirmed1.TaskID != confirmed2.TaskID {
		t.Fatalf("expected idempotent confirm replay, got created=%v c1=%+v c2=%+v err=%v", replayedCreated, confirmed1, confirmed2, err)
	}
	claimed, err := store.claimQueuedTask(ctx, proj.ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	compRes, err := store.runExperimentComparison(ctx, proj.ProjectID, claimed.Inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, proj.ProjectID, claimed, taskSucceeded, "", compRes); err != nil {
		t.Fatal(err)
	}

	const claimLine = "样本干预组均值为 12。"
	v1Body := "# 升级核查初稿\n\n" + claimLine + "\n"
	docV1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "study/upgrade.md", "", v1Body)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{})
	st := strings.Index(v1Body, claimLine)
	linkReq := httptest.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1%s/%s/files/versions/%s/comparison-links", projectsPath, proj.ProjectID, docV1.VersionID),
		strings.NewReader(fmt.Sprintf(`{"taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`, task.TaskID, st, st+len(claimLine))))
	linkReq.Header.Set("Content-Type", "application/json")
	linkRes := httptest.NewRecorder()
	handler.ServeHTTP(linkRes, linkReq)
	if linkRes.Code != http.StatusCreated {
		t.Fatalf("create link = %d: %s", linkRes.Code, linkRes.Body.String())
	}
	var linkRec manuscriptEvidenceLink
	if err := json.Unmarshal(linkRes.Body.Bytes(), &linkRec); err != nil {
		t.Fatal(err)
	}

	// Simulate pre-v74 database state (v73 without manuscript_evidence_reviews), close, and reopen to verify v73 -> v74 migration!
	if _, err := store.db.ExecContext(ctx, `DROP TABLE IF EXISTS manuscript_evidence_reviews; PRAGMA user_version = 73`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	handler = NewHandler(store, nil, HandlerConfig{})

	var migratedVer int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&migratedVer); err != nil || migratedVer != 74 {
		t.Fatalf("expected migrated user_version=74, got %d (%v)", migratedVer, err)
	}

	// Save V2 and verify dual-tab concurrent edit conflict (409 REVISION_CONFLICT) leaves V2 untouched
	v2Body := "# 升级核查二稿\n\n" + claimLine + "\n"
	docV2, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "study/upgrade.md", docV1.SHA256, v2Body)
	if err != nil {
		t.Fatal(err)
	}
	staleTabReq := httptest.NewRequestWithContext(ctx, http.MethodPut,
		fmt.Sprintf("http://127.0.0.1%s/%s/files/text", projectsPath, proj.ProjectID),
		strings.NewReader(fmt.Sprintf(`{"path":"study/upgrade.md","baseSha256":%q,"content":"stale overwrite"}`, docV1.SHA256)))
	staleTabReq.Header.Set("Content-Type", "application/json")
	staleTabRes := httptest.NewRecorder()
	handler.ServeHTTP(staleTabRes, staleTabReq)
	if staleTabRes.Code != http.StatusConflict {
		t.Fatalf("expected 409 REVISION_CONFLICT on dual-tab stale baseSha256, got %d: %s", staleTabRes.Code, staleTabRes.Body.String())
	}

	// Record a v74 evidence review decision (rebind to V2)
	st2 := strings.Index(v2Body, claimLine)
	rebindBody := fmt.Sprintf(`{"requestId":"q1-rebind","sourceLinkId":%q,"observedInputVersionId":%q,"action":"rebind","taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
		linkRec.LinkID, csvDoc.VersionID, task.TaskID, st2, st2+len(claimLine))
	revReq := httptest.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, docV2.VersionID),
		strings.NewReader(rebindBody))
	revReq.Header.Set("Content-Type", "application/json")
	revRes := httptest.NewRecorder()
	handler.ServeHTTP(revRes, revReq)
	if revRes.Code != http.StatusOK && revRes.Code != http.StatusCreated {
		t.Fatalf("apply evidence review = %d: %s", revRes.Code, revRes.Body.String())
	}

	// Cross-project write attempt MUST fail with 404 and leave otherProj clean (0 wrong-project writes)
	crossReq := httptest.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1%s/%s/files/versions/%s/evidence-reviews", projectsPath, otherProj.ProjectID, docV2.VersionID),
		strings.NewReader(rebindBody))
	crossReq.Header.Set("Content-Type", "application/json")
	crossRes := httptest.NewRecorder()
	handler.ServeHTTP(crossRes, crossReq)
	if crossRes.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on cross-project evidence review write, got %d: %s", crossRes.Code, crossRes.Body.String())
	}

	// Consistency backup -> inspect ZIP entries -> restore to separate empty directory -> reconcile versions, links, SHA-256, and tasks!
	backupRes := httptest.NewRecorder()
	handler.ServeHTTP(backupRes, httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/workspace-backup", nil))
	if backupRes.Code != http.StatusOK {
		t.Fatalf("workspace-backup = %d: %s", backupRes.Code, backupRes.Body.String())
	}
	backupBytes := backupRes.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(backupBytes), int64(len(backupBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, zf := range zr.File {
		if strings.Contains(zf.Name, "cc-switch") {
			t.Fatalf("backup ZIP unexpectedly included cc-switch entry: %s", zf.Name)
		}
		rc, oErr := zf.Open()
		if oErr != nil {
			t.Fatal(oErr)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		if bytes.Contains(raw, []byte(syntheticIsolatedToken)) {
			t.Fatalf("backup ZIP entry %s leaked isolated cc-switch credential!", zf.Name)
		}
	}

	restoreParent := t.TempDir()
	backupZipPath := filepath.Join(restoreParent, "q1-backup.zip")
	if err := os.WriteFile(backupZipPath, backupBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	restoredDir := filepath.Join(restoreParent, "restored-v74")
	if err := RestoreWorkspace(ctx, backupZipPath, restoredDir); err != nil {
		t.Fatalf("RestoreWorkspace failed: %v", err)
	}
	restoredStore, err := Open(restoredDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restoredStore.Close() }()

	var srcVersions, dstVersions, srcLinks, dstLinks, srcReviews, dstReviews int
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_versions WHERE project_id = ?`, proj.ProjectID).Scan(&srcVersions)
	_ = restoredStore.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_versions WHERE project_id = ?`, proj.ProjectID).Scan(&dstVersions)
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_comparison_links WHERE project_id = ?`, proj.ProjectID).Scan(&srcLinks)
	_ = restoredStore.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_comparison_links WHERE project_id = ?`, proj.ProjectID).Scan(&dstLinks)
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_evidence_reviews WHERE project_id = ?`, proj.ProjectID).Scan(&srcReviews)
	_ = restoredStore.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_evidence_reviews WHERE project_id = ?`, proj.ProjectID).Scan(&dstReviews)
	if srcVersions != dstVersions || srcLinks != dstLinks || srcReviews != dstReviews || dstLinks != 2 || dstReviews != 1 {
		t.Fatalf("restored counts mismatch: versions %d/%d links %d/%d reviews %d/%d",
			srcVersions, dstVersions, srcLinks, dstLinks, srcReviews, dstReviews)
	}
	restoredLatest, err := restoredStore.workspaceFile(ctx, proj.ProjectID, "study/upgrade.md")
	if err != nil || restoredLatest.VersionID != docV2.VersionID || restoredLatest.SHA256 != docV2.SHA256 {
		t.Fatalf("restored latest manuscript mismatch: got %+v (%v), want %+v", restoredLatest, err, docV2.WorkspaceFile)
	}
}
