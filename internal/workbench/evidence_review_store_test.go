package workbench

	import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runLocalPairedComparisonForEvidenceTest(t *testing.T, store *Store, projectID, reqPrefix, csvVersionID string) Task {
	t.Helper()
	ctx := t.Context()
	task, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       projectID,
		RequestID:       reqPrefix + "-propose",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "配对指标对比",
		InputVersionIDs: []string{csvVersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        projectID,
		TaskID:           task.TaskID,
		RequestID:        reqPrefix + "-confirm",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.claimQueuedTask(ctx, projectID, false)
	if err != nil {
		t.Fatal(err)
	}
	compRes, err := store.runExperimentComparison(ctx, projectID, claimed.Inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, projectID, claimed, taskSucceeded, "", compRes); err != nil {
		t.Fatal(err)
	}
	return claimed
}

func TestEvidenceReviewMigration(t *testing.T) {
	ctx := t.Context()
	v73Dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(v73Dir, "objects"), 0o700); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", workspaceSQLiteURI(filepath.Join(v73Dir, workspaceDatabase), "_pragma=foreign_keys(1)"))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(rawDB, 73); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	var preVer int
	if err := rawDB.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&preVer); err != nil || preVer != 73 {
		_ = rawDB.Close()
		t.Fatalf("expected v73 pre-upgrade DB, got %d (%v)", preVer, err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 1. Upgrade v73 -> v74 via Open, then close and reopen repeatedly.
	store, err := Open(v73Dir)
	if err != nil {
		t.Fatal(err)
	}
	var ver int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&ver); err != nil || ver != 74 {
		_ = store.Close()
		t.Fatalf("expected upgraded SQLite user_version=74, got %d (%v)", ver, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(v73Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()

	handler := NewHandler(store, nil, HandlerConfig{})
	callHTTP := func(h http.Handler, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "e2-mig-proj",
		Title:      "证据复核迁移与归档测试",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	csvDoc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n10,12\n")
	if err != nil {
		t.Fatal(err)
	}
	task := runLocalPairedComparisonForEvidenceTest(t, store, proj.ProjectID, "mig-cmp-1", csvDoc.VersionID)
	ms1 := "# 摘要\n\n摘要。\n\n# 引言\n\n实验组均值为 12 分钟。\n"
	v1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", "", ms1)
	if err != nil {
		t.Fatal(err)
	}
	target := "实验组均值为 12 分钟。"
	start1 := strings.Index(ms1, target)
	link1, _, err := store.createManuscriptEvidence(ctx, proj.ProjectID, v1.VersionID, manuscriptEvidenceInput{
		TaskID: task.TaskID,
		Metric: "variantMean",
		Start:  start1,
		End:    start1 + len(target),
	})
	if err != nil {
		t.Fatal(err)
	}
	ms2 := "# 摘要（修订）\n\n摘要。\n\n# 引言\n\n删除了原统计句。\n"
	v2, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", v1.SHA256, ms2)
	if err != nil {
		t.Fatal(err)
	}

	// Dismiss link1 on v2 with reason.
	callHTTP(handler, http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v2.VersionID),
		fmt.Sprintf(`{"requestId":"mig-dismiss-1","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"引言精简删除该句"}`,
			link1.LinkID, csvDoc.VersionID),
		http.StatusCreated)

	// 2. Single-project archive export -> preview & import must explicitly disclose unmigrated comparison tasks & review history without fabricating verified records.
	archReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1"+projectsPath+"/"+proj.ProjectID+"/archive-export", nil)
	archRes := httptest.NewRecorder()
	handler.ServeHTTP(archRes, archReq)
	if archRes.Code != http.StatusOK {
		t.Fatalf("archive-export = %d: %s", archRes.Code, archRes.Body.String())
	}
	archiveZIP := archRes.Body.Bytes()

	prevReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1"+projectsPath+"/archive-import/preview", bytes.NewReader(archiveZIP))
	prevReq.Header.Set("Content-Type", "application/zip")
	prevRec := httptest.NewRecorder()
	handler.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("archive-import/preview = %d: %s", prevRec.Code, prevRec.Body.String())
	}
	var archPreview struct {
		UnmigratedComparisonTasks int    `json:"unmigratedComparisonTasks"`
		UnmigratedEvidenceLinks   int    `json:"unmigratedEvidenceLinks"`
		UnmigratedEvidenceReviews int    `json:"unmigratedEvidenceReviews"`
		UnmigratedNotice          string `json:"unmigratedNotice"`
	}
	if err := json.Unmarshal(prevRec.Body.Bytes(), &archPreview); err != nil {
		t.Fatal(err)
	}
	if archPreview.UnmigratedComparisonTasks != 1 || archPreview.UnmigratedEvidenceLinks != 1 || archPreview.UnmigratedEvidenceReviews != 1 || archPreview.UnmigratedNotice == "" {
		t.Fatalf("expected archive preview to disclose unmigrated paired task & evidence review counts (1,1,1), got %+v", archPreview)
	}

	impReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1"+projectsPath+"/archive-import", bytes.NewReader(archiveZIP))
	impReq.Header.Set("Content-Type", "application/zip")
	impReq.Header.Set("X-Request-Id", "mig-arch-imp-1")
	impRec := httptest.NewRecorder()
	handler.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusCreated {
		t.Fatalf("archive-import = %d: %s", impRec.Code, impRec.Body.String())
	}
	var imported struct {
		Project                   Project `json:"project"`
		UnmigratedComparisonTasks int     `json:"unmigratedComparisonTasks"`
		UnmigratedEvidenceLinks   int     `json:"unmigratedEvidenceLinks"`
		UnmigratedEvidenceReviews int     `json:"unmigratedEvidenceReviews"`
		UnmigratedNotice          string  `json:"unmigratedNotice"`
	}
	if err := json.Unmarshal(impRec.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	if imported.UnmigratedComparisonTasks != 1 || imported.UnmigratedEvidenceReviews != 1 {
		t.Fatalf("expected archive import result to disclose unmigrated counts, got %+v", imported)
	}
	var fabricatedLinks, fabricatedReviews int
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_comparison_links WHERE project_id = ?`, imported.Project.ProjectID).Scan(&fabricatedLinks)
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_evidence_reviews WHERE project_id = ?`, imported.Project.ProjectID).Scan(&fabricatedReviews)
	if fabricatedLinks != 0 || fabricatedReviews != 0 {
		t.Fatalf("archive import must never fabricate verified links/reviews: links=%d reviews=%d", fabricatedLinks, fabricatedReviews)
	}

	// 3. Whole-workspace backup & restore into an isolated directory preserves decisions.
	bkpReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/workspace-backup", nil)
	bkpRes := httptest.NewRecorder()
	handler.ServeHTTP(bkpRes, bkpReq)
	if bkpRes.Code != http.StatusOK {
		t.Fatalf("workspace-backup = %d", bkpRes.Code)
	}
	bkpZip := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(bkpZip, bkpRes.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	restoredDir := filepath.Join(t.TempDir(), "restored")
	if err := RestoreWorkspace(ctx, bkpZip, restoredDir); err != nil {
		t.Fatal(err)
	}
	restoredStore, err := Open(restoredDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restoredStore.Close() }()
	restoredHandler := NewHandler(restoredStore, nil, HandlerConfig{})

	chkRestored := callHTTP(restoredHandler, http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, v2.VersionID),
		`{"stage":"draft"}`, http.StatusOK)
	var chkRep paperCheckReport
	if err := json.Unmarshal(chkRestored.Body.Bytes(), &chkRep); err != nil {
		t.Fatal(err)
	}
	if chkRep.EvidenceReview == nil || chkRep.EvidenceReview.PendingCount != 0 {
		t.Fatalf("expected dismissed link to remain resolved after backup restore, got %+v", chkRep.EvidenceReview)
	}

	// 4. File deletion and project deletion clean up manuscript_evidence_reviews without FK violations.
	callHTTP(restoredHandler, http.MethodDelete,
		fmt.Sprintf("%s/%s/files/text?path=paper%%2Fmain.md", projectsPath, proj.ProjectID), "", http.StatusOK)
	pLatest, err := store.getProject(ctx, proj.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(handler, http.MethodDelete,
		fmt.Sprintf("%s/%s", projectsPath, proj.ProjectID),
		fmt.Sprintf(`{"expectedRevision":%d,"confirmTitle":%q}`, pLatest.Revision, pLatest.Title),
		http.StatusOK)
}

func TestEvidenceReviewDecision(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	handler := NewHandler(store, nil, HandlerConfig{})

	callHTTP := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}

	projA, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "e2-dec-a",
		Title:      "版本证据复核决定A",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "e2-dec-b",
		Title:      "跨项目隔离B",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	docB, err := store.saveWorkspaceDocument(ctx, projB.ProjectID, "paper/main.md", "", "# B\n\n隔离内容。\n")
	if err != nil {
		t.Fatal(err)
	}

	csvDoc, err := store.saveWorkspaceDocument(ctx, projA.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n10,12\n10,12\n")
	if err != nil {
		t.Fatal(err)
	}
	task := runLocalPairedComparisonForEvidenceTest(t, store, projA.ProjectID, "e2-cmp-task", csvDoc.VersionID)

	// v1: bind two links with Chinese + emoji (testing multi-byte UTF-8 offsets):
	//   linkA: "实验组（🌱绿地）日均停留 15 分钟。" against variantMean=12 (intentional mismatch 15 vs 12)
	//   linkB: "对照组基线停留为 10 分钟。" against baselineMean=10
	sentA15 := "实验组（🌱绿地）日均停留 15 分钟。"
	sentB10 := "对照组基线停留为 10 分钟。"
	msV1 := strings.Join([]string{
		"# 校园绿地研究",
		"",
		"## 结果",
		"",
		sentA15,
		sentB10,
	}, "\n") + "\n"
	v1, err := store.saveWorkspaceDocument(ctx, projA.ProjectID, "paper/main.md", "", msV1)
	if err != nil {
		t.Fatal(err)
	}
	startA1 := strings.Index(msV1, sentA15)
	linkA1, _, err := store.createManuscriptEvidence(ctx, projA.ProjectID, v1.VersionID, manuscriptEvidenceInput{
		TaskID: task.TaskID,
		Metric: "variantMean",
		Start:  startA1,
		End:    startA1 + len(sentA15),
	})
	if err != nil {
		t.Fatal(err)
	}
	startB1 := strings.Index(msV1, sentB10)
	linkB1, _, err := store.createManuscriptEvidence(ctx, projA.ProjectID, v1.VersionID, manuscriptEvidenceInput{
		TaskID: task.TaskID,
		Metric: "baselineMean",
		Start:  startB1,
		End:    startB1 + len(sentB10),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Save v2 (title edit only; both sentences unmodified): check reports 2 unique matches.
	msV2 := strings.Replace(msV1, "# 校园绿地研究", "# 校园绿地研究（修订版）", 1)
	v2, err := store.saveWorkspaceDocument(ctx, projA.ProjectID, "paper/main.md", v1.SHA256, msV2)
	if err != nil {
		t.Fatal(err)
	}
	chkV2 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projA.ProjectID, v2.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var repV2 paperCheckReport
	if err := json.Unmarshal(chkV2.Body.Bytes(), &repV2); err != nil {
		t.Fatal(err)
	}
	if repV2.EvidenceReview == nil || repV2.EvidenceReview.PendingCount != 2 {
		t.Fatalf("expected 2 pending items on v2, got %+v", repV2.EvidenceReview)
	}

	var candA2 evidenceReviewItem
	for _, it := range repV2.EvidenceReview.Items {
		if it.SourceLinkID == linkA1.LinkID {
			candA2 = it
		}
	}
	if candA2.Match != "unique" || candA2.StartByte == nil || candA2.EndByte == nil {
		t.Fatalf("expected unique UTF-8 candidate for unmodified Chinese+emoji sentence, got %+v", candA2)
	}

	// Cross-project 404 checks.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projB.ProjectID, docB.VersionID),
		fmt.Sprintf(`{"requestId":"cross-proj-1","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"cross"}`,
			linkA1.LinkID, csvDoc.VersionID),
		http.StatusNotFound)
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, docB.VersionID),
		fmt.Sprintf(`{"requestId":"cross-proj-2","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"cross"}`,
			linkA1.LinkID, csvDoc.VersionID),
		http.StatusNotFound)

	// Rebind linkA1 on v2 (confirming unmodified "15" sentence): 201 Created, replay 200 OK, same-id-diff-params 409, concurrent opposite 409!
	rebindBody := fmt.Sprintf(`{"requestId":"rebind-a-v2","sourceLinkId":%q,"observedInputVersionId":%q,"action":"rebind","taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
		linkA1.LinkID, csvDoc.VersionID, task.TaskID, *candA2.StartByte, *candA2.EndByte)
	rebindRes1 := callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		rebindBody, http.StatusCreated)
	var rebindRec struct {
		RequestID              string `json:"requestId"`
		Action                 string `json:"action"`
		TargetVersionID        string `json:"targetVersionId"`
		SourceLinkID           string `json:"sourceLinkId"`
		ResultLinkID           string `json:"resultLinkId"`
		ObservedInputVersionID string `json:"observedInputVersionId"`
	}
	if err := json.Unmarshal(rebindRes1.Body.Bytes(), &rebindRec); err != nil {
		t.Fatal(err)
	}
	if rebindRec.ResultLinkID == "" || rebindRec.ResultLinkID == linkA1.LinkID {
		t.Fatalf("expected new resultLinkId on v2, got %+v", rebindRec)
	}
	// Equivalent replay -> 200 OK, still only 1 link on v2 and 1 evidence.reviewed event (without prose or reason leakage!).
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		rebindBody, http.StatusOK)
	// Same requestId with different action -> 409 Conflict.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		fmt.Sprintf(`{"requestId":"rebind-a-v2","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"changed mind"}`,
			linkA1.LinkID, csvDoc.VersionID),
		http.StatusConflict)
	// Second tab attempting opposite decision with new requestId -> 409 Conflict.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		fmt.Sprintf(`{"requestId":"tab2-opposite","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"tab 2 dismiss"}`,
			linkA1.LinkID, csvDoc.VersionID),
		http.StatusConflict)

	var v2LinkCount int
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_comparison_links WHERE project_id = ? AND manuscript_version_id = ?`, projA.ProjectID, v2.VersionID).Scan(&v2LinkCount)
	if v2LinkCount != 1 {
		t.Fatalf("expected idempotent replay to create exactly 1 link on v2, got %d", v2LinkCount)
	}
	eventsSnap, err := store.readProjectEventsSnapshot(ctx, projA.ProjectID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	evCount := 0
	for _, ev := range eventsSnap.Items {
		if ev.Kind == "evidence.reviewed" {
			evCount++
			if strings.Contains(string(ev.Payload), "实验组") || strings.Contains(ev.Summary, "实验组") {
				t.Fatalf("evidence.reviewed event must not leak manuscript prose: %+v", ev)
			}
		}
	}
	if evCount != 1 {
		t.Fatalf("expected exactly 1 evidence.reviewed event after replay, got %d", evCount)
	}

	// Re-check v2: confirming 15 STILL reports numerical mismatch (15 vs 12), while unhandled linkB1 remains pending (pendingCount=1)!
	chkV2After := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projA.ProjectID, v2.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var repV2After paperCheckReport
	_ = json.Unmarshal(chkV2After.Body.Bytes(), &repV2After)
	if repV2After.EvidenceReview == nil || repV2After.EvidenceReview.Compared != 1 || repV2After.EvidenceReview.Mismatched != 1 || repV2After.EvidenceReview.PendingCount != 1 {
		t.Fatalf("confirming 15 against 12 must report compared=1 mismatched=1 pendingCount=1, got %+v", repV2After.EvidenceReview)
	}

	// 2. Save v3: edit 15 -> 12 ("missing" literal match), duplicate sentB10 twice ("multiple" match)!
	//    Notice: linkB1 from v1 was never handled on v2, AND rebindRec.ResultLinkID from v2 now independently enters pending review on v3!
	sentA12 := "实验组（🌱绿地）日均停留 12 分钟。"
	msV3 := strings.Join([]string{
		"# 校园绿地研究（修订版）",
		"",
		"## 结果",
		"",
		sentA12,
		sentB10,
		sentB10,
	}, "\n") + "\n"
	v3, err := store.saveWorkspaceDocument(ctx, projA.ProjectID, "paper/main.md", v2.SHA256, msV3)
	if err != nil {
		t.Fatal(err)
	}
	// Stale tab attempting new decision on old v2 -> 409 Conflict (while original replay on v2 still returns 200 OK!).
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		fmt.Sprintf(`{"requestId":"stale-v2-tab","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"stale tab"}`,
			linkB1.LinkID, csvDoc.VersionID),
		http.StatusConflict)
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v2.VersionID),
		rebindBody, http.StatusOK)

	chkV3 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projA.ProjectID, v3.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var repV3 paperCheckReport
	_ = json.Unmarshal(chkV3.Body.Bytes(), &repV3)
	if repV3.EvidenceReview == nil || repV3.EvidenceReview.PendingCount != 2 {
		t.Fatalf("expected 2 pending items on v3 (v2's result link + unhandled v1 linkB1, with v1 linkA1 excluded), got %+v", repV3.EvidenceReview)
	}
	bySource := map[string]evidenceReviewItem{}
	for _, it := range repV3.EvidenceReview.Items {
		bySource[it.SourceLinkID] = it
	}
	if _, leakedOldA1 := bySource[linkA1.LinkID]; leakedOldA1 {
		t.Fatalf("superseded v1 linkA1 must not reappear on v3: %+v", repV3.EvidenceReview.Items)
	}
	if bySource[rebindRec.ResultLinkID].Match != "missing" {
		t.Fatalf("expected edited 15->12 sentence to have match='missing' (never fuzzy-matched), got %+v", bySource[rebindRec.ResultLinkID])
	}
	if bySource[linkB1.LinkID].Match != "multiple" {
		t.Fatalf("expected duplicated sentence to have match='multiple', got %+v", bySource[linkB1.LinkID])
	}

	// Manually select sentA12 on v3 and rebind rebindRec.ResultLinkID -> mismatched becomes 0!
	startA3 := strings.Index(msV3, sentA12)
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v3.VersionID),
		fmt.Sprintf(`{"requestId":"rebind-a12-v3","sourceLinkId":%q,"observedInputVersionId":%q,"action":"rebind","taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
			rebindRec.ResultLinkID, csvDoc.VersionID, task.TaskID, startA3, startA3+len(sentA12)),
		http.StatusCreated)

	// Dismiss without reason -> 422; dismiss linkB1 with confidential reason -> 201, reason must not appear in project_events!
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v3.VersionID),
		fmt.Sprintf(`{"requestId":"dismiss-no-reason","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"   "}`,
			linkB1.LinkID, csvDoc.VersionID),
		http.StatusUnprocessableEntity)
	secretReason := "CONFIDENTIAL_DISMISS_REASON_DO_NOT_EMIT"
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projA.ProjectID, v3.VersionID),
		fmt.Sprintf(`{"requestId":"dismiss-b1-v3","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":%q}`,
			linkB1.LinkID, csvDoc.VersionID, secretReason),
		http.StatusCreated)

	eventsSnap2, _ := store.readProjectEventsSnapshot(ctx, projA.ProjectID, 0, 100)
	for _, ev := range eventsSnap2.Items {
		if strings.Contains(string(ev.Payload), secretReason) || strings.Contains(ev.Summary, secretReason) {
			t.Fatalf("project_events leaked dismiss reason text: %+v", ev)
		}
	}

	chkV3Done := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projA.ProjectID, v3.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var repV3Done paperCheckReport
	_ = json.Unmarshal(chkV3Done.Body.Bytes(), &repV3Done)
	if repV3Done.EvidenceReview == nil || repV3Done.EvidenceReview.PendingCount != 0 || repV3Done.EvidenceReview.Compared != 1 || repV3Done.EvidenceReview.Mismatched != 0 {
		t.Fatalf("expected v3 compared=1 mismatched=0 pendingCount=0, got %+v", repV3Done.EvidenceReview)
	}

	// 3. Restore v1 (same SHA-256 as v1, new versionId v4): v3's active link enters pending review on v4 (not silently lost!).
	v4, err := store.restoreWorkspaceVersion(ctx, projA.ProjectID, v1.VersionID, v3.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	chkV4 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projA.ProjectID, v4.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var repV4 paperCheckReport
	_ = json.Unmarshal(chkV4.Body.Bytes(), &repV4)
	if repV4.EvidenceReview == nil || repV4.EvidenceReview.PendingCount != 1 {
		t.Fatalf("expected restored v4 (same SHA-256 as v1) to have 1 pending item from v3's active link, got %+v", repV4.EvidenceReview)
	}

	// 4. 101 cross-version pending items pagination (25 per page, full pendingCount=101, stable ordinal DESC cursor).
	projPage, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "e2-page-101",
		Title:      "跨版 101 条分页测试",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	csvP, err := store.saveWorkspaceDocument(ctx, projPage.ProjectID, "data/p.csv", "", "baseline,variant\n1,2\n1,2\n")
	if err != nil {
		t.Fatal(err)
	}
	taskP := runLocalPairedComparisonForEvidenceTest(t, store, projPage.ProjectID, "page-cmp", csvP.VersionID)
	var linesBuilder strings.Builder
	linesBuilder.WriteString("# 分页测试稿\n\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&linesBuilder, "第 %03d 条观测实验组值为 2。\n", i)
	}
	bodyP1 := linesBuilder.String()
	pV1, err := store.saveWorkspaceDocument(ctx, projPage.ProjectID, "paper/page.md", "", bodyP1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		needle := fmt.Sprintf("第 %03d 条观测实验组值为 2。", i)
		pos := strings.Index(bodyP1, needle)
		if _, _, err := store.createManuscriptEvidence(ctx, projPage.ProjectID, pV1.VersionID, manuscriptEvidenceInput{
			TaskID: taskP.TaskID,
			Metric: "variantMean",
			Start:  pos,
			End:    pos + len(needle),
		}); err != nil {
			t.Fatal(err)
		}
	}
	bodyP2 := strings.Replace(bodyP1, "# 分页测试稿", "# 分页测试稿 v2", 1)
	pV2, err := store.saveWorkspaceDocument(ctx, projPage.ProjectID, "paper/page.md", pV1.SHA256, bodyP2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 60; i < 101; i++ {
		needle := fmt.Sprintf("第 %03d 条观测实验组值为 2。", i)
		pos := strings.Index(bodyP2, needle)
		if _, _, err := store.createManuscriptEvidence(ctx, projPage.ProjectID, pV2.VersionID, manuscriptEvidenceInput{
			TaskID: taskP.TaskID,
			Metric: "variantMean",
			Start:  pos,
			End:    pos + len(needle),
		}); err != nil {
			t.Fatal(err)
		}
	}
	bodyP3 := strings.Replace(bodyP2, "# 分页测试稿 v2", "# 分页测试稿 v3", 1)
	pV3, err := store.saveWorkspaceDocument(ctx, projPage.ProjectID, "paper/page.md", pV2.SHA256, bodyP3)
	if err != nil {
		t.Fatal(err)
	}

	var seenIDs []string
	seenSet := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		pages++
		route := fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, projPage.ProjectID, pV3.VersionID)
		if cursor != "" {
			route += "?before=" + cursor
		}
		pageRes := callHTTP(http.MethodGet, route, "", http.StatusOK)
		var pageSummary struct {
			PendingCount int                  `json:"pendingCount"`
			NextBefore   string               `json:"nextBefore"`
			Items        []evidenceReviewItem `json:"items"`
		}
		if err := json.Unmarshal(pageRes.Body.Bytes(), &pageSummary); err != nil {
			t.Fatal(err)
		}
		if pageSummary.PendingCount != 101 {
			t.Fatalf("page %d expected full pendingCount=101, got %d", pages, pageSummary.PendingCount)
		}
		if len(pageSummary.Items) > 25 {
			t.Fatalf("page %d exceeded page size 25: %d", pages, len(pageSummary.Items))
		}
		for _, it := range pageSummary.Items {
			if seenSet[it.SourceLinkID] {
				t.Fatalf("duplicate item %s across evidence review pagination", it.SourceLinkID)
			}
			seenSet[it.SourceLinkID] = true
			seenIDs = append(seenIDs, it.SourceLinkID)
		}
		if pageSummary.NextBefore == "" {
			break
		}
		cursor = pageSummary.NextBefore
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seenIDs) != 101 || pages != 5 {
		t.Fatalf("expected 101 items across 5 pages (25*4 + 1), got %d items across %d pages", len(seenIDs), pages)
	}
}

func TestEvidenceReviewSourceChange(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	handler := NewHandler(store, nil, HandlerConfig{})

	callHTTP := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}

	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "e3-src-proj",
		Title:      "数据换版重算与保留历史口径",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}

	// CSV v1: baselineMean = 10, variantMean = 12.
	csvV1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n10,12\n10,12\n")
	if err != nil {
		t.Fatal(err)
	}
	task1 := runLocalPairedComparisonForEvidenceTest(t, store, proj.ProjectID, "e3-cmp-v1", csvV1.VersionID)

	// Manuscript v1: same line binds two metrics (variantMean=12 on "实验组均值 12 分钟", baselineMean=10 on "基线均值 10 分钟").
	clauseVar := "实验组均值 12 分钟"
	clauseBase := "基线均值 10 分钟"
	msV1 := "# 摘要\n\n摘要。\n\n# 结果\n\n" + clauseVar + "，高于" + clauseBase + "。\n"
	v1, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", "", msV1)
	if err != nil {
		t.Fatal(err)
	}
	varStart := strings.Index(msV1, clauseVar)
	linkVar1, _, err := store.createManuscriptEvidence(ctx, proj.ProjectID, v1.VersionID, manuscriptEvidenceInput{
		TaskID: task1.TaskID,
		Metric: "variantMean",
		Start:  varStart,
		End:    varStart + len(clauseVar),
	})
	if err != nil {
		t.Fatal(err)
	}
	baseStart := strings.Index(msV1, clauseBase)
	linkBase1, _, err := store.createManuscriptEvidence(ctx, proj.ProjectID, v1.VersionID, manuscriptEvidenceInput{
		TaskID: task1.TaskID,
		Metric: "baselineMean",
		Start:  baseStart,
		End:    baseStart + len(clauseBase),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Update CSV to v2 (variant: 11, 14, 14 -> variantMean = 13; baselineMean = 10) on the SAME manuscript version v1!
	csvV2, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/visits.csv", csvV1.SHA256, "baseline,variant\n10,11\n10,14\n10,14\n")
	if err != nil {
		t.Fatal(err)
	}

	chk1 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, v1.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var rep1 paperCheckReport
	if err := json.Unmarshal(chk1.Body.Bytes(), &rep1); err != nil {
		t.Fatal(err)
	}
	if rep1.EvidenceReview == nil || rep1.EvidenceReview.PendingCount != 2 || rep1.EvidenceReview.SourceChangedCount != 2 {
		t.Fatalf("expected 2 pending sourceChanged items on same manuscript version v1 after CSV update, got %+v", rep1.EvidenceReview)
	}

	// Stale observedInputVersionId (csvV1 instead of csvV2) -> 409 Conflict.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		fmt.Sprintf(`{"requestId":"e3-stale-obs","sourceLinkId":%q,"observedInputVersionId":%q,"action":"keep_original","reason":"保留首轮"}`,
			linkBase1.LinkID, csvV1.VersionID),
		http.StatusConflict)

	// keep_original without reason -> 422.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		fmt.Sprintf(`{"requestId":"e3-keep-noreason","sourceLinkId":%q,"observedInputVersionId":%q,"action":"keep_original","reason":""}`,
			linkBase1.LinkID, csvV2.VersionID),
		http.StatusUnprocessableEntity)

	// 1. Author chooses keep_original on linkBase1 for csvV2 -> 201 Created, replay 200 OK, shows historicalSource ("采用历史来源").
	keepBody := fmt.Sprintf(`{"requestId":"e3-keep-base","sourceLinkId":%q,"observedInputVersionId":%q,"action":"keep_original","reason":"基线对照组采用首轮冻结样本口径"}`,
		linkBase1.LinkID, csvV2.VersionID)
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		keepBody, http.StatusCreated)
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		keepBody, http.StatusOK)

	// 2. Run rerun comparison task2 on csvV2 (variantMean = 13). Also verify cancelled/failed rerun proposal does not mutate linkVar1.
	cancelledProp, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       proj.ProjectID,
		RequestID:       "e3-rerun-cancel-prop",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "取消的重算尝试",
		InputVersionIDs: []string{csvV2.VersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        proj.ProjectID,
		TaskID:           cancelledProp.TaskID,
		RequestID:        "e3-rerun-cancel-do",
		Action:           cancelTask,
		ExpectedRevision: cancelledProp.Revision,
	}, false); err != nil {
		t.Fatal(err)
	}

	task2 := runLocalPairedComparisonForEvidenceTest(t, store, proj.ProjectID, "e3-cmp-v2", csvV2.VersionID)

	// Same-version rebind must reject old task1 (pinned to csvV1, not latest csvV2) -> 422.
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		fmt.Sprintf(`{"requestId":"e3-rebind-oldtask","sourceLinkId":%q,"observedInputVersionId":%q,"action":"rebind","taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
			linkVar1.LinkID, csvV2.VersionID, task1.TaskID, varStart, varStart+len(clauseVar)),
		http.StatusUnprocessableEntity)

	// Same-version rebind of linkVar1 to rerun task2 (variantMean = 13) -> 201 Created!
	rebindRes := callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		fmt.Sprintf(`{"requestId":"e3-rebind-var2","sourceLinkId":%q,"observedInputVersionId":%q,"action":"rebind","taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
			linkVar1.LinkID, csvV2.VersionID, task2.TaskID, varStart, varStart+len(clauseVar)),
		http.StatusCreated)
	var rebindRec evidenceReviewReceipt
	if err := json.Unmarshal(rebindRes.Body.Bytes(), &rebindRec); err != nil || rebindRec.ResultLinkID == "" {
		t.Fatalf("expected resultLinkId from same-version rerun rebind, got %+v (%v)", rebindRec, err)
	}

	// Verify original linkVar1 is preserved in SQLite history (3 total rows), while active links on v1 are only linkBase1 (historicalSource=true) + linkVar2 (value=13).
	var rawTotalLinks int
	_ = store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manuscript_comparison_links WHERE project_id = ?`, proj.ProjectID).Scan(&rawTotalLinks)
	if rawTotalLinks != 3 {
		t.Fatalf("expected 3 immutable rows in manuscript_comparison_links (original preserved), got %d", rawTotalLinks)
	}
	activeLinksRes := callHTTP(http.MethodGet, fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, proj.ProjectID, v1.VersionID), "", http.StatusOK)
	var activeLinksPage struct {
		Items []manuscriptEvidenceLink `json:"items"`
	}
	if err := json.Unmarshal(activeLinksRes.Body.Bytes(), &activeLinksPage); err != nil {
		t.Fatal(err)
	}
	if len(activeLinksPage.Items) != 2 {
		t.Fatalf("expected 2 active links on v1 (superseded linkVar1 excluded), got %+v", activeLinksPage.Items)
	}

	// Re-check v1: pendingCount=0, sourceChangedCount=0, compared=2, mismatched=1 (prose still says 12 vs rerun 13; base 10 matches 10 via historical source!).
	chk2 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, v1.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var rep2 paperCheckReport
	_ = json.Unmarshal(chk2.Body.Bytes(), &rep2)
	if rep2.EvidenceReview == nil || rep2.EvidenceReview.PendingCount != 0 || rep2.EvidenceReview.SourceChangedCount != 0 ||
		rep2.EvidenceReview.Compared != 2 || rep2.EvidenceReview.Mismatched != 1 {
		t.Fatalf("expected pending=0 sourceChanged=0 compared=2 mismatched=1 (12 vs 13), got %+v", rep2.EvidenceReview)
	}

	// Project memory summary: 0 unresolved AffectedClaims on csvV2, and EvidenceChain labels historical source!
	mem2, err := store.projectMemorySummary(ctx, proj.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(mem2.AffectedClaims) != 0 {
		t.Fatalf("expected 0 unresolved AffectedClaims after keep_original + rebind on csvV2, got %+v", mem2.AffectedClaims)
	}
	sawHistoricalLabel := false
	for _, ec := range mem2.EvidenceChain {
		if ec.LinkID == linkVar1.LinkID {
			t.Fatalf("superseded linkVar1 must not appear in active project EvidenceChain: %+v", ec)
		}
		if ec.LinkID == linkBase1.LinkID && strings.Contains(ec.SourceSummary, "采用历史来源") {
			sawHistoricalLabel = true
		}
	}
	if !sawHistoricalLabel {
		t.Fatalf("expected keep_original link in EvidenceChain to display '采用历史来源', got %+v", mem2.EvidenceChain)
	}

	// 3. Third CSV update (csvV3):
	//    - Superseded linkVar1 MUST NOT revive!
	//    - Active linkVar2 (rebindRec.ResultLinkID) AND kept-original linkBase1 BOTH reopen for csvV3!
	csvV3, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/visits.csv", csvV2.SHA256, "baseline,variant\n11,15\n11,15\n11,15\n")
	if err != nil {
		t.Fatal(err)
	}
	// Stale confirmation referencing csvV2 when csvV3 is now current -> 409 Conflict!
	callHTTP(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v1.VersionID),
		fmt.Sprintf(`{"requestId":"e3-stale-v2-after-v3","sourceLinkId":%q,"observedInputVersionId":%q,"action":"keep_original","reason":"stale v2"}`,
			rebindRec.ResultLinkID, csvV2.VersionID),
		http.StatusConflict)

	chk3 := callHTTP(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, v1.VersionID), `{"stage":"draft"}`, http.StatusOK)
	var rep3 paperCheckReport
	_ = json.Unmarshal(chk3.Body.Bytes(), &rep3)
	if rep3.EvidenceReview == nil || rep3.EvidenceReview.PendingCount != 2 {
		t.Fatalf("expected 2 reopened items on csvV3 (linkBase1 + linkVar2, without reviving linkVar1), got %+v", rep3.EvidenceReview)
	}
	for _, it := range rep3.EvidenceReview.Items {
		if it.SourceLinkID == linkVar1.LinkID {
			t.Fatalf("superseded linkVar1 resurrected on third CSV update: %+v", rep3.EvidenceReview.Items)
		}
		if it.LatestInputVersionID != csvV3.VersionID {
			t.Fatalf("expected latestInputVersionId=%s, got %+v", csvV3.VersionID, it)
		}
	}
	mem3, err := store.projectMemorySummary(ctx, proj.ProjectID)
	if err != nil || len(mem3.AffectedClaims) != 2 {
		t.Fatalf("expected 2 reopened AffectedClaims after third CSV update, got %+v (%v)", mem3.AffectedClaims, err)
	}
}
