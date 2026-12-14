package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectNextActionPriority(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()

	handler := NewHandler(store, nil, HandlerConfig{})
	fetchSummary := func(projectID string) ProjectMemorySummary {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+projectsPath+"/"+projectID+"/memory-summary", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET memory-summary %s = %d: %s", projectID, rec.Code, rec.Body.String())
		}
		var out ProjectMemorySummary
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode memory-summary: %v", err)
		}
		return out
	}

	// 1. Empty project -> kind == "start", and non-network paper project does not mark network-dataset-card as recommended.
	proj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "u2-proj-main",
		Title:      "城市微更新居民满意度研究",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatalf("createProject: %v", err)
	}
	otherProj, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "u2-proj-other",
		Title:      "无关平行项目",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatalf("createProject other: %v", err)
	}

	s0 := fetchSummary(proj.ProjectID)
	if s0.NextAction == nil || s0.NextAction.Kind != "start" {
		t.Fatalf("expected empty project nextAction=start, got %+v", s0.NextAction)
	}
	for _, mf := range s0.MethodologyFiles {
		if mf.ID == "network-dataset-card" && mf.Recommended {
			t.Fatalf("non-network paper must not recommend complex-network dataset card by default: %+v", mf)
		}
	}

	// Cross-project isolation: save an identical path "paper/main.md" with mismatched evidence in otherProj;
	// proj MUST still report "start" and never leak otherProj's file or evidence!
	otherCSV, err := store.saveWorkspaceDocument(ctx, otherProj.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n10,12\n")
	if err != nil {
		t.Fatal(err)
	}
	otherTask := runLocalPairedComparisonForEvidenceTest(t, store, otherProj.ProjectID, "other-cmp", otherCSV.VersionID)
	otherMDText := "# 平行项目\n\n实验组均值 99 分钟。\n"
	otherMD, err := store.saveWorkspaceDocument(ctx, otherProj.ProjectID, "paper/main.md", "", otherMDText)
	if err != nil {
		t.Fatal(err)
	}
	otherSentence := "实验组均值 99 分钟。"
	otherIdx := strings.Index(otherMDText, otherSentence)
	if _, _, err := store.createManuscriptEvidence(ctx, otherProj.ProjectID, otherMD.VersionID, manuscriptEvidenceInput{
		TaskID: otherTask.TaskID,
		Metric: "variantMean",
		Start:  otherIdx,
		End:    otherIdx + len(otherSentence),
	}); err != nil {
		t.Fatal(err)
	}
	if sCross := fetchSummary(proj.ProjectID); sCross.NextAction == nil || sCross.NextAction.Kind != "start" {
		t.Fatalf("cross-project identical path leaked into nextAction: %+v", sCross.NextAction)
	}

	// 2. Prepare proj with:
	//    - a saved notes file ("notes/outline.md")
	//    - a primary manuscript ("paper/main.md") that undergoes TWO edits after evidence binding
	//      (including inserting blank lines in an intermediate save!), plus a duplicate-sentence test
	//    - a workflow awaiting checkpoint confirmation ("WAITING_CHECKPOINT")
	if _, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "notes/outline.md", "", "# 提纲笔记\n"); err != nil {
		t.Fatal(err)
	}
	csvDoc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n8,11\n12,13\n")
	if err != nil {
		t.Fatal(err)
	}
	cmpTask := runLocalPairedComparisonForEvidenceTest(t, store, proj.ProjectID, "u2-cmp", csvDoc.VersionID)

	v1Content := "# 摘要\n摘要段落。\n# 结果\n实验组日均停留 12 分钟。\n"
	v1Doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", "", v1Content)
	if err != nil {
		t.Fatal(err)
	}
	claimSentence := "实验组日均停留 12 分钟。"
	claimStart := strings.Index(v1Content, claimSentence)
	link1, _, err := store.createManuscriptEvidence(ctx, proj.ProjectID, v1Doc.VersionID, manuscriptEvidenceInput{
		TaskID: cmpTask.TaskID,
		Metric: "variantMean",
		Start:  claimStart,
		End:    claimStart + len(claimSentence),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Intermediate save V2 adds blank lines before the sentence, then V3 updates the title — sentence is now on line 7!
	v2Content := "# 摘要\n\n摘要段落。\n\n\n# 结果\n实验组日均停留 12 分钟。\n"
	v2Doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", v1Doc.SHA256, v2Content)
	if err != nil {
		t.Fatal(err)
	}
	v3Content := "# 摘要（定稿版）\n\n摘要段落。\n\n\n# 结果\n实验组日均停留 12 分钟。\n"
	v3Doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", v2Doc.SHA256, v3Content)
	if err != nil {
		t.Fatal(err)
	}

	// Insert a WAITING_CHECKPOINT workflow run: workflow MUST win Priority 1 over reviewEvidence and resumeFile!
	wfRunID := "wf-waiting-u2"
	if _, err := store.db.ExecContext(ctx, `INSERT INTO workflow_runs
		(run_id, project_id, status, step_no, checkpoints, created_at, workflow_key, evidence_json, target_paper_count, options_json,
		 range_start, range_end, model_id, model_name, reasoning_effort, model_connection, step_models_json, project_title)
		VALUES (?, ?, 'WAITING_CHECKPOINT', 1, 1, '2026-12-14T08:00:00Z', 'paper-v1', '[]', 0, '{}', 0, -1, 'default', 'test-model', '', '', '{}', ?)`,
		wfRunID, proj.ProjectID, proj.Title); err != nil {
		t.Fatalf("insert waiting workflow: %v", err)
	}

	s1 := fetchSummary(proj.ProjectID)
	if s1.NextAction == nil || s1.NextAction.Kind != "workflow" || s1.NextAction.RunID != wfRunID {
		t.Fatalf("expected workflow priority 1 with runId=%s, got %+v", wfRunID, s1.NextAction)
	}

	// 3. Complete the workflow -> reviewEvidence MUST win Priority 2, locating V3 line 7 across intermediate blank-line edits!
	if _, err := store.db.ExecContext(ctx, `UPDATE workflow_runs SET status = 'COMPLETED', revision = revision + 1 WHERE run_id = ?`, wfRunID); err != nil {
		t.Fatal(err)
	}
	s2 := fetchSummary(proj.ProjectID)
	if s2.NextAction == nil || s2.NextAction.Kind != "reviewEvidence" {
		t.Fatalf("expected reviewEvidence priority 2 after workflow completes, got %+v", s2.NextAction)
	}
	if s2.NextAction.VersionID != v3Doc.VersionID || s2.NextAction.Path != "paper/main.md" || s2.NextAction.SourceLinkID != link1.LinkID || s2.NextAction.Line != 7 {
		t.Fatalf("expected exact V3 line 7 for link %s, got %+v", link1.LinkID, s2.NextAction)
	}

	// 4. Duplicate sentence ambiguity check: if V4 repeats the exact same sentence twice, line MUST be 0 (open review list without guessing line)!
	v4Content := v3Content + "\n## 讨论\n实验组日均停留 12 分钟。\n"
	v4Doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, "paper/main.md", v3Doc.SHA256, v4Content)
	if err != nil {
		t.Fatal(err)
	}
	sAmbig := fetchSummary(proj.ProjectID)
	if sAmbig.NextAction == nil || sAmbig.NextAction.Kind != "reviewEvidence" || sAmbig.NextAction.VersionID != v4Doc.VersionID || sAmbig.NextAction.Line != 0 {
		t.Fatalf("ambiguous duplicate sentence must report line=0 (review list first), got %+v", sAmbig.NextAction)
	}

	// 5. Dismiss link1 on V4 -> resumeFile MUST win Priority 3, pointing to the latest user-saved file (paper/main.md @ V4)!
	dismissReq := httptest.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("http://127.0.0.1%s/%s/files/versions/%s/evidence-reviews", projectsPath, proj.ProjectID, v4Doc.VersionID),
		strings.NewReader(fmt.Sprintf(`{"requestId":"u2-dismiss-1","sourceLinkId":%q,"observedInputVersionId":%q,"action":"dismiss","reason":"合并讨论表述"}`,
			link1.LinkID, csvDoc.VersionID)))
	dismissReq.Header.Set("Content-Type", "application/json")
	dismissRec := httptest.NewRecorder()
	handler.ServeHTTP(dismissRec, dismissReq)
	if dismissRec.Code != http.StatusCreated {
		t.Fatalf("dismiss evidence review = %d: %s", dismissRec.Code, dismissRec.Body.String())
	}

	s3 := fetchSummary(proj.ProjectID)
	if s3.NextAction == nil || s3.NextAction.Kind != "resumeFile" || s3.NextAction.VersionID != v4Doc.VersionID || s3.NextAction.Path != "paper/main.md" {
		t.Fatalf("expected resumeFile priority 3 for paper/main.md V4, got %+v", s3.NextAction)
	}

	// 6. Archive project -> archived project MUST NOT emit any writable nextAction!
	if _, err := store.db.ExecContext(ctx, `UPDATE projects SET status = 'ARCHIVED', revision = revision + 1 WHERE project_id = ?`, proj.ProjectID); err != nil {
		t.Fatal(err)
	}
	sArchived := fetchSummary(proj.ProjectID)
	if sArchived.NextAction != nil {
		t.Fatalf("archived project must not emit writable nextAction, got %+v", sArchived.NextAction)
	}
}
