package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEvidenceReviewScope(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	projA, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "ev-scope-a",
		Title:      "校园绿地项目",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "ev-scope-b",
		Title:      "同名隔离项目",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := NewHandler(store, nil, HandlerConfig{})
	reqJSON := func(method, route, body string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var reader *strings.Reader
		if body == "" {
			reader = strings.NewReader("")
		} else {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+route, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s %s returned %d, want %d: %s", method, route, res.Code, wantStatus, res.Body.String())
		}
		return res
	}

	saveDoc := func(projectID, filePath, baseSha, content string) WorkspaceDocument {
		t.Helper()
		doc, err := store.saveWorkspaceDocument(ctx, projectID, filePath, baseSha, content)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}

	// 1. Unlinked 32% claim in project B with same path paper/main.md -> isolated and linked=0, compared=0.
	docB := saveDoc(projB.ProjectID, "paper/main.md", "", "# 校园绿地使用行为研究\n\n## 结果\n\n干预后访问频率提升了 32%。\n")

	// 2. Common sample in project A.
	csvV1 := saveDoc(projA.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n8,11\n12,13\n")
	task, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       projA.ProjectID,
		RequestID:       "pair-visits",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "配对指标对比",
		InputVersionIDs: []string{csvV1.VersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        projA.ProjectID,
		TaskID:           task.TaskID,
		RequestID:        "confirm-visits",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.claimQueuedTask(ctx, projA.ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	compRes, err := store.runExperimentComparison(ctx, projA.ProjectID, claimed.Inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, projA.ProjectID, claimed, taskSucceeded, "", compRes); err != nil {
		t.Fatal(err)
	}

	const sentence = "干预后周访问次数均值为 15 次。"
	v1Text := strings.Join([]string{
		"# 校园绿地使用行为研究",
		"",
		"## 结果",
		"",
		sentence,
	}, "\n") + "\n"
	docV1 := saveDoc(projA.ProjectID, "paper/main.md", "", v1Text)
	startV1 := strings.Index(v1Text, sentence)
	if startV1 < 0 {
		t.Fatal("sentence not found in v1")
	}

	linksRoute := func(projectID, versionID string) string {
		return fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, projectID, versionID)
	}
	checkRoute := func(projectID, versionID string) string {
		return fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, projectID, versionID)
	}

	linkPayload := fmt.Sprintf(`{"taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`,
		task.TaskID, startV1, startV1+len(sentence))
	var createdLink manuscriptEvidenceLink
	if err := json.Unmarshal(reqJSON(http.MethodPost, linksRoute(projA.ProjectID, docV1.VersionID), linkPayload, http.StatusCreated).Body.Bytes(), &createdLink); err != nil {
		t.Fatal(err)
	}

	type checkResponse struct {
		paperCheckReport
		EvidenceReview *struct {
			Linked             int `json:"linked"`
			Compared           int `json:"compared"`
			Mismatched         int `json:"mismatched"`
			PendingCount       int `json:"pendingCount"`
			SourceChangedCount int `json:"sourceChangedCount"`
			Items              []struct {
				SourceLinkID    string `json:"sourceLinkId"`
				SourceVersionID string `json:"sourceVersionId"`
				SourcePath      string `json:"sourcePath"`
				InputVersionID  string `json:"inputVersionId"`
				TaskID          string `json:"taskId"`
				Metric          string `json:"metric"`
				Value           string `json:"value"`
				Text            string `json:"text"`
				Match           string `json:"match"`
				SourceChanged   bool   `json:"sourceChanged"`
				StartByte       *int   `json:"startByte"`
				EndByte         *int   `json:"endByte"`
				Line            int    `json:"line"`
			} `json:"items"`
		} `json:"evidenceReview"`
	}
	runCheck := func(projectID, versionID string) checkResponse {
		t.Helper()
		res := reqJSON(http.MethodPost, checkRoute(projectID, versionID), `{"stage":"final"}`, http.StatusOK)
		var out checkResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Verify V1 check: linked=1, compared=1, mismatched=1, pendingCount=0, evidence_number_mismatch at line 5.
	repV1 := runCheck(projA.ProjectID, docV1.VersionID)
	if repV1.EvidenceReview == nil {
		t.Fatalf("expected evidenceReview in check response, got nil")
	}
	if repV1.EvidenceReview.Linked != 1 || repV1.EvidenceReview.Compared != 1 ||
		repV1.EvidenceReview.Mismatched != 1 || repV1.EvidenceReview.PendingCount != 0 {
		t.Fatalf("unexpected v1 evidenceReview counts: %+v", repV1.EvidenceReview)
	}
	foundMismatchLine5 := false
	for _, d := range repV1.Diagnostics {
		if d.Rule == "evidence_number_mismatch" && d.Line == 5 {
			foundMismatchLine5 = true
		}
	}
	if !foundMismatchLine5 {
		t.Fatalf("expected evidence_number_mismatch on line 5, got %+v", repV1.Diagnostics)
	}

	// Verify title edit V2: "研究" -> "调查", linked=0, compared=0, pendingCount=1.
	v2Text := strings.Replace(v1Text, "校园绿地使用行为研究", "校园绿地使用行为调查", 1)
	docV2 := saveDoc(projA.ProjectID, "paper/main.md", docV1.SHA256, v2Text)
	repV2 := runCheck(projA.ProjectID, docV2.VersionID)
	if repV2.EvidenceReview == nil {
		t.Fatalf("expected evidenceReview in v2 check response")
	}
	if repV2.EvidenceReview.Linked != 0 || repV2.EvidenceReview.Compared != 0 ||
		repV2.EvidenceReview.Mismatched != 0 || repV2.EvidenceReview.PendingCount != 1 ||
		len(repV2.EvidenceReview.Items) != 1 {
		t.Fatalf("unexpected v2 evidenceReview: %+v", repV2.EvidenceReview)
	}
	itemV2 := repV2.EvidenceReview.Items[0]
	wantStartV2 := strings.Index(v2Text, sentence)
	if itemV2.SourceLinkID != createdLink.LinkID || itemV2.SourceVersionID != docV1.VersionID ||
		itemV2.SourcePath != "paper/main.md" || itemV2.InputVersionID != csvV1.VersionID ||
		itemV2.TaskID != task.TaskID || itemV2.Metric != "variantMean" || itemV2.Value != "12" ||
		itemV2.Text != sentence || itemV2.Match != "unique" || itemV2.SourceChanged ||
		itemV2.StartByte == nil || *itemV2.StartByte != wantStartV2 ||
		itemV2.EndByte == nil || *itemV2.EndByte != wantStartV2+len(sentence) || itemV2.Line != 5 {
		t.Fatalf("unexpected v2 candidate item: %+v", itemV2)
	}

	// Verify V3 continuous save with extra blank line still preserves pendingCount=1.
	docV3 := saveDoc(projA.ProjectID, "paper/main.md", docV2.SHA256, v2Text+"\n")
	repV3 := runCheck(projA.ProjectID, docV3.VersionID)
	if repV3.EvidenceReview == nil || repV3.EvidenceReview.Linked != 0 || repV3.EvidenceReview.PendingCount != 1 {
		t.Fatalf("expected v3 to retain pendingCount=1, got %+v", repV3.EvidenceReview)
	}

	// Verify V4 rollback to exact same SHA-256 digest as V1 still tracks by versionId (linked=0, pendingCount=1).
	docV4 := saveDoc(projA.ProjectID, "paper/main.md", docV3.SHA256, v1Text)
	if docV4.SHA256 != docV1.SHA256 || docV4.VersionID == docV1.VersionID {
		t.Fatalf("expected v4 to have same sha256 as v1 but new versionId: v1=%+v v4=%+v", docV1, docV4)
	}
	repV4 := runCheck(projA.ProjectID, docV4.VersionID)
	if repV4.EvidenceReview == nil || repV4.EvidenceReview.Linked != 0 || repV4.EvidenceReview.PendingCount != 1 {
		t.Fatalf("expected v4 same-digest new version to remain unreviewed (linked=0, pendingCount=1), got %+v", repV4.EvidenceReview)
	}

	// Old version still has original link; new version GET comparison-links is empty.
	var v1Links, v3Links struct {
		Items []manuscriptEvidenceLink `json:"items"`
	}
	if err := json.Unmarshal(reqJSON(http.MethodGet, linksRoute(projA.ProjectID, docV1.VersionID), "", http.StatusOK).Body.Bytes(), &v1Links); err != nil {
		t.Fatal(err)
	}
	if len(v1Links.Items) != 1 || v1Links.Items[0].LinkID != createdLink.LinkID {
		t.Fatalf("expected v1 links intact, got %+v", v1Links)
	}
	if err := json.Unmarshal(reqJSON(http.MethodGet, linksRoute(projA.ProjectID, docV3.VersionID), "", http.StatusOK).Body.Bytes(), &v3Links); err != nil {
		t.Fatal(err)
	}
	if len(v3Links.Items) != 0 {
		t.Fatalf("expected v3 comparison-links empty, got %+v", v3Links)
	}

	// Cross-project isolation & unlinked 32% claim in project B.
	repB := runCheck(projB.ProjectID, docB.VersionID)
	if repB.EvidenceReview == nil || repB.EvidenceReview.Linked != 0 || repB.EvidenceReview.Compared != 0 ||
		repB.EvidenceReview.PendingCount != 0 || len(repB.EvidenceReview.Items) != 0 {
		t.Fatalf("expected project B isolated with 0 linked/compared/pending, got %+v", repB.EvidenceReview)
	}

	// Multi-number selection requires manual confirmation notice.
	multiSentence := "基线 10 次提升至方案 12 次。"
	multiText := "# 校园绿地多数字核对\n\n## 结果\n\n" + multiSentence + "\n"
	docMulti := saveDoc(projA.ProjectID, "paper/multi.md", "", multiText)
	multiStart := strings.Index(multiText, multiSentence)
	reqJSON(http.MethodPost, linksRoute(projA.ProjectID, docMulti.VersionID),
		fmt.Sprintf(`{"taskId":%q,"metric":"variantMean","startByte":%d,"endByte":%d}`, task.TaskID, multiStart, multiStart+len(multiSentence)),
		http.StatusCreated)
	repMulti := runCheck(projA.ProjectID, docMulti.VersionID)
	if repMulti.EvidenceReview == nil || repMulti.EvidenceReview.Linked != 1 || repMulti.EvidenceReview.Compared != 1 || repMulti.EvidenceReview.Mismatched != 0 {
		t.Fatalf("unexpected multi-number evidenceReview: %+v", repMulti.EvidenceReview)
	}
	foundMultiDiag := false
	for _, d := range repMulti.Diagnostics {
		if d.Rule == "evidence_multiple_numbers" && strings.Contains(d.Message, "多数字需人工确认") {
			foundMultiDiag = true
		}
	}
	if !foundMultiDiag {
		t.Fatalf("expected multi-number manual confirmation diagnostic, got %+v", repMulti.Diagnostics)
	}

	// Structure-only check task explicitly states structure-only scope.
	structRes, err := store.runManuscriptCheck(ctx, projA.ProjectID, taskInput{
		VersionID: docV1.VersionID,
		Path:      docV1.Path,
		SHA256:    docV1.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(structRes.markdown, "仅结构检查") {
		t.Fatalf("expected runManuscriptCheck to mark structure-only scope, got:\n%s", structRes.markdown)
	}
}
