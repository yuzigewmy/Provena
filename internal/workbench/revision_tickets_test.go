package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"research-agent/internal/executor"
	"research-agent/internal/inference"
)

func TestRevisionTicketTargets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const v1Content = "# 绿地恢复研究\n首轮方法句需要润色。\n结论句重复词 与 结论句重复词。\n"
	const r2EditedLine = "第二轮需要补充零模型对照实验。"
	const r2Content = "# 绿地恢复研究\n" + r2EditedLine + "\n结论句重复词 与 结论句重复词。\n"
	const curContent = "# 绿地恢复研究\n首轮方法句需要润色。\n独立结论句需要限定边界。\n"

	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		var output string
		switch call {
		case 1:
			// Round 1 review on v1: finding #1 (prose_only) + finding #2 (duplicate quote on line 3 -> ambiguous)
			output = `{"score":4,"recommendation":"REVISE","summary":"首轮评审。","findings":[` +
				`{"line":2,"quote":"首轮方法句需要润色。","severity":"minor","finding":"过渡表述不够清晰","suggestion":"压缩表述提高衔接"},` +
				`{"line":3,"quote":"结论句重复词","severity":"minor","finding":"存在过度断言","suggestion":"收缩主张并限定边界"}` +
				`]}`
		case 2:
			// Revision after Round 1
			output = fmt.Sprintf(`{"edits":[{"line":2,"replacement":%q}]}`, r2EditedLine)
		case 3:
			// Round 2 review on round-02.md: finding #1 ALSO has findingNumber=1!
			output = fmt.Sprintf(`{"score":6,"recommendation":"ACCEPT","summary":"次轮评审。","findings":[`+
				`{"line":2,"quote":%q,"severity":"major","finding":"缺少零模型对照","suggestion":"补充 1000 次零模型补实验并报告 z-score"}`+
				`]}`, r2EditedLine)
		case 4:
			// Manuscript review on curDoc (2 findings)
			output = `{"score":72,"recommendation":"REVISE","summary":"模拟评审。","findings":[` +
				`{"number":1,"line":2,"quote":"首轮方法句需要润色。","severity":"minor","finding":"方法陈述笼统","suggestion":"改为明确采样时段"},` +
				`{"number":2,"line":3,"quote":"独立结论句需要限定边界。","severity":"minor","finding":"存在过度断言","suggestion":"收缩主张并限定校园样本边界"}` +
				`]}`
		case 5:
			// Selection edit suggestion for finding #1
			output = `{"replacement":"明确按月在同一时段采样。","reason":"补齐采样频次。"}`
		case 6:
			// Finding recheck for finding #1 returns UNVERIFIABLE -> ticket #1 becomes "blocked"
			output = `{"verdict":"UNVERIFIABLE","reason":"尚缺定量采样窗口。","line":2,"quote":"明确按月在同一时段采样。"}`
		case 7:
			// Selection edit suggestion for finding #2
			output = `{"replacement":"仅在校园样本边界内成立。","reason":"收缩结论范围。"}`
		case 8:
			// Finding recheck for finding #2 returns RESOLVED -> ticket #2 becomes "verified"
			output = `{"verdict":"RESOLVED","reason":"已限定校园样本边界。","line":3,"quote":"仅在校园样本边界内成立。"}`
		default:
			t.Errorf("unexpected model call %d", call)
			http.Error(w, "unexpected call", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", output)
	}))
	t.Cleanup(upstream.Close)

	model, err := inference.New(inference.Config{BaseURL: upstream.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// Deliberately leave ExecutorBridge == nil to verify offline /revision-tickets availability as well.
	handler := NewHandler(store, nil, HandlerConfig{Model: model, EditModelName: "fixture-edit"})

	reqJSON := func(method, path, body string, want int, dst any) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d (want %d): %s", method, path, res.Code, want, res.Body.String())
		}
		if dst != nil {
			if err := json.Unmarshal(res.Body.Bytes(), dst); err != nil {
				t.Fatalf("decode %s: %v (%s)", path, err, res.Body.String())
			}
		}
	}

	project, _, err := store.createProject(ctx, createProjectInput{RequestID: "u3-proj", Title: "工单定位项目", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	v1Doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "study/main.md", "", v1Content)
	if err != nil {
		t.Fatal(err)
	}
	// Save a newer v2 of study/main.md so v1 becomes historical!
	v2Doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "study/main.md", v1Doc.SHA256, "# 绿地恢复研究（新版标题）\n首轮方法句需要润色。\n结论句重复词 与 结论句重复词。\n")
	if err != nil || v2Doc.VersionID == v1Doc.VersionID {
		t.Fatalf("save v2 failed: %v", err)
	}

	projectPath := projectsPath + "/" + project.ProjectID
	autoBase := projectPath + "/files/versions/" + v1Doc.VersionID + "/automatic-reviews"
	var startedAuto struct {
		ReviewID string `json:"reviewId"`
		Status   string `json:"status"`
	}
	reqJSON(http.MethodPost, autoBase, `{"requestId":"auto-1","target":"期刊初审","maxRounds":2,"targetScore":6}`, http.StatusAccepted, &startedAuto)

	var doneAuto struct {
		ReviewID string `json:"reviewId"`
		Status   string `json:"status"`
		Rounds   []struct {
			Number    int    `json:"number"`
			VersionID string `json:"versionId"`
			Path      string `json:"path"`
		} `json:"rounds"`
	}
	for {
		reqJSON(http.MethodGet, autoBase+"/"+startedAuto.ReviewID, "", http.StatusOK, &doneAuto)
		if doneAuto.Status == taskSucceeded {
			break
		}
		if doneAuto.Status != taskQueued && doneAuto.Status != taskRunning {
			t.Fatalf("automatic review failed: %+v", doneAuto)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(doneAuto.Rounds) != 2 {
		t.Fatalf("expected 2 automatic review rounds, got %d", len(doneAuto.Rounds))
	}
	round1Ver := doneAuto.Rounds[0].VersionID
	round2Ver := doneAuto.Rounds[1].VersionID
	if round1Ver != v1Doc.VersionID || round2Ver == round1Ver {
		t.Fatalf("unexpected round versions: r1=%s r2=%s", round1Ver, round2Ver)
	}

	// Query tickets for this automatic review: Round 1 and Round 2 both have findingNumber=1!
	var ticketResp struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+startedAuto.ReviewID, "", http.StatusOK, &ticketResp)
	if len(ticketResp.Items) != 3 {
		t.Fatalf("expected 3 distinct tickets across 2 rounds, got %d: %+v", len(ticketResp.Items), ticketResp.Items)
	}

	byRoundAndNum := map[string]executor.RevisionTicket{}
	for _, tk := range ticketResp.Items {
		key := fmt.Sprintf("r%d_f%d", tk.RoundNumber, tk.FindingNumber)
		byRoundAndNum[key] = tk
	}
	r1f1, ok1 := byRoundAndNum["r1_f1"]
	r1f2, ok2 := byRoundAndNum["r1_f2"]
	r2f1, ok3 := byRoundAndNum["r2_f1"]
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing expected per-round tickets: %+v", byRoundAndNum)
	}
	// Round 1 finding #1 targets v1 (which is superseded by v2 -> historical) with exact byte span.
	if r1f1.SourceVersionID != v1Doc.VersionID || r1f1.TargetStatus != "historical" || r1f1.StartByte == nil || r1f1.EndByte == nil {
		t.Fatalf("r1f1 expected historical resolved span on v1 (%s), got %+v", v1Doc.VersionID, r1f1)
	}
	if gotQuote := v1Content[*r1f1.StartByte:*r1f1.EndByte]; gotQuote != "首轮方法句需要润色。" {
		t.Fatalf("r1f1 byte span extracted %q", gotQuote)
	}
	// Round 1 finding #2 quote ("结论句重复词") appears twice on line 3 -> ambiguous, no byte span!
	if r1f2.TargetStatus != "ambiguous" || r1f2.StartByte != nil || r1f2.EndByte != nil {
		t.Fatalf("r1f2 duplicate quote on same line must be ambiguous without byte span, got %+v", r1f2)
	}
	// Round 2 finding #1 ALSO has findingNumber=1, but binds strictly to round2Ver (latest on its round path -> resolved)!
	if r2f1.SourceVersionID != round2Ver || r2f1.TargetStatus != "resolved" || r2f1.Category != TicketRerunExperiment || r2f1.StartByte == nil {
		t.Fatalf("r2f1 expected resolved rerun_experiment on round2Ver (%s), got %+v", round2Ver, r2f1)
	}
	if gotQuote := r2Content[*r2f1.StartByte:*r2f1.EndByte]; gotQuote != r2EditedLine {
		t.Fatalf("r2f1 byte span extracted %q, want %q", gotQuote, r2EditedLine)
	}

	// Legacy bare review_run_id rows + duplicate ticket deduplication:
	if err := store.saveRevisionTickets(ctx, project.ProjectID, startedAuto.ReviewID, []executor.RevisionTicket{
		{
			TicketID:      "tkt_legacy_dup",
			ReviewRunID:   startedAuto.ReviewID,
			FindingNumber: 1,
			Category:      TicketProseOnly,
			LineStart:     2,
			LineEnd:       2,
			Quote:         "首轮方法句需要润色。",
			Finding:       "过渡表述不够清晰",
			Suggestion:    "压缩表述提高衔接",
			RecheckStatus: "open",
		},
		{
			TicketID:      "tkt_legacy_unknown",
			ReviewRunID:   startedAuto.ReviewID,
			FindingNumber: 1,
			Category:      TicketProseOnly,
			LineStart:     2,
			LineEnd:       2,
			Quote:         "不存在于任何轮次的旧引用。",
			Finding:       "无来源意见",
			Suggestion:    "人工核对",
			RecheckStatus: "open",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Second automatic_review record where Round 1 and Round 2 share identical finding #1 and a legacy bare ticket row -> ambiguous!
	ambRevID := "amb_auto_rev"
	now := time.Now().UTC().Format(createdAtLayout)
	roundsJSON, _ := json.Marshal([]automaticReviewRound{
		{
			Number: 1, VersionID: v1Doc.VersionID, SHA256: v1Doc.SHA256, Path: v1Doc.Path, Score: 4, Summary: "R1",
			Findings: []reviewFinding{{Number: 1, Line: 2, Quote: "首轮方法句需要润色。", Severity: "minor", Finding: "相同意见", Suggestion: "改写"}},
		},
		{
			Number: 2, VersionID: v2Doc.VersionID, SHA256: v2Doc.SHA256, Path: v2Doc.Path, Score: 4, Summary: "R2",
			Findings: []reviewFinding{{Number: 1, Line: 2, Quote: "首轮方法句需要润色。", Severity: "minor", Finding: "相同意见", Suggestion: "改写"}},
		},
	})
	if _, err := store.db.ExecContext(ctx, `INSERT INTO tasks
		(project_id, task_id, instruction, status, markdown, created_at, automatic_review)
		VALUES (?, ?, 'target', 'SUCCEEDED', '', ?, 1)`,
		project.ProjectID, ambRevID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO automatic_reviews
		(project_id, task_id, request_id, source_version_id, working_version_id, max_rounds, target_score, criteria, stop_reason, rounds_json)
		VALUES (?, ?, 'req-amb', ?, ?, 2, 6, '{}', 'NO_PROGRESS', ?)`,
		project.ProjectID, ambRevID, v1Doc.VersionID, v2Doc.VersionID, string(roundsJSON)); err != nil {
		t.Fatal(err)
	}
	if err := store.saveRevisionTickets(ctx, project.ProjectID, ambRevID, []executor.RevisionTicket{{
		TicketID:      "tkt_legacy_same_across_rounds",
		ReviewRunID:   ambRevID,
		FindingNumber: 1,
		Category:      TicketProseOnly,
		LineStart:     2,
		LineEnd:       2,
		Quote:         "首轮方法句需要润色。",
		Finding:       "相同意见",
		Suggestion:    "改写",
		RecheckStatus: "open",
	}}); err != nil {
		t.Fatal(err)
	}

	var ticketRespAfterLegacy struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+startedAuto.ReviewID, "", http.StatusOK, &ticketRespAfterLegacy)
	if len(ticketRespAfterLegacy.Items) != 4 {
		t.Fatalf("expected 4 items after deduplicating tkt_legacy_dup, got %d: %+v", len(ticketRespAfterLegacy.Items), ticketRespAfterLegacy.Items)
	}
	for _, tk := range ticketRespAfterLegacy.Items {
		if tk.TicketID == "tkt_legacy_unknown" {
			if tk.TargetStatus != "unresolved" || tk.SourceVersionID != "" || tk.StartByte != nil {
				t.Fatalf("expected orphan legacy ticket to stay unresolved without guessing version, got %+v", tk)
			}
		}
	}

	var ambResp struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+ambRevID, "", http.StatusOK, &ambResp)
	if len(ambResp.Items) != 1 || ambResp.Items[0].TargetStatus != "ambiguous" || ambResp.Items[0].SourceVersionID != "" || ambResp.Items[0].StartByte != nil {
		t.Fatalf("expected legacy ticket matching 2 rounds to be ambiguous with empty sourceVersionId, got %+v", ambResp.Items)
	}

	// Manuscript review + selection_edit + finding_recheck status verification:
	curDoc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/recheck.md", "", curContent)
	if err != nil {
		t.Fatal(err)
	}
	msBase := projectPath + "/files/versions/" + curDoc.VersionID + "/reviews"
	var startedMS struct {
		ReviewID string `json:"reviewId"`
	}
	reqJSON(http.MethodPost, msBase, `{"target":"生态学报"}`, http.StatusAccepted, &startedMS)
	var doneMS struct {
		ReviewID string `json:"reviewId"`
		Status   string `json:"status"`
	}
	for {
		reqJSON(http.MethodGet, msBase+"/"+startedMS.ReviewID, "", http.StatusOK, &doneMS)
		if doneMS.Status == taskSucceeded {
			break
		}
		if doneMS.Status != taskQueued && doneMS.Status != taskRunning {
			t.Fatalf("manuscript review failed: %+v", doneMS)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var msTickets struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+startedMS.ReviewID, "", http.StatusOK, &msTickets)
	if len(msTickets.Items) != 2 {
		t.Fatalf("expected 2 manuscript review tickets, got %+v", msTickets.Items)
	}
	msByNum := map[int]executor.RevisionTicket{}
	for _, tk := range msTickets.Items {
		msByNum[tk.FindingNumber] = tk
	}
	tk1, tk2 := msByNum[1], msByNum[2]
	if tk1.RecheckStatus != "open" || tk2.RecheckStatus != "open" || tk1.TargetStatus != "resolved" || tk2.Category != TicketUpdateContractLedger {
		t.Fatalf("unexpected initial manuscript tickets: tk1=%+v tk2=%+v", tk1, tk2)
	}

	// Finding #1: generate finding edit, apply it -> MUST STILL be "open", then run recheck (UNVERIFIABLE -> "blocked")
	editBase1 := projectPath + "/files/versions/" + curDoc.VersionID + "/edits"
	var edit1 struct {
		EditID string `json:"editId"`
		Status string `json:"status"`
	}
	reqJSON(http.MethodPost, msBase+"/"+startedMS.ReviewID+"/findings/1/edits",
		fmt.Sprintf(`{"requestId":"ed-1","baseVersionId":%q}`, curDoc.VersionID),
		http.StatusAccepted, &edit1)
	for {
		reqJSON(http.MethodGet, editBase1+"/"+edit1.EditID, "", http.StatusOK, &edit1)
		if edit1.Status == taskSucceeded {
			break
		}
		if edit1.Status != taskQueued && edit1.Status != taskRunning {
			t.Fatalf("edit1 failed: %+v", edit1)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// CRITICAL ASSERTION: Generating a revision suggestion MUST NOT auto-mark ticket as "verified"!
	var msTicketsAfterSuggest struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+startedMS.ReviewID, "", http.StatusOK, &msTicketsAfterSuggest)
	for _, tk := range msTicketsAfterSuggest.Items {
		if tk.RecheckStatus != "open" {
			t.Fatalf("generating selection_edit suggestion must NOT mark ticket verified, got %+v", tk)
		}
	}

	var appliedDoc1 WorkspaceDocument
	reqJSON(http.MethodPost, editBase1+"/"+edit1.EditID+"/apply", "", http.StatusOK, &appliedDoc1)

	// Wait for automatic finding_recheck #1 -> UNVERIFIABLE -> "blocked"
	var recheck1 FindingRecheck
	for {
		reqJSON(http.MethodGet, editBase1+"/"+edit1.EditID+"/recheck", "", http.StatusOK, &recheck1)
		if recheck1.Status == taskSucceeded {
			break
		}
		if recheck1.Status != taskQueued && recheck1.Status != taskRunning {
			t.Fatalf("recheck1 failed: %+v", recheck1)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Finding #2 on appliedDoc1 via review finding edit -> apply -> recheck RESOLVED -> "verified"
	editBase2 := projectPath + "/files/versions/" + appliedDoc1.VersionID + "/edits"
	var edit2 struct {
		EditID string `json:"editId"`
		Status string `json:"status"`
	}
	reqJSON(http.MethodPost, msBase+"/"+startedMS.ReviewID+"/findings/2/edits",
		fmt.Sprintf(`{"requestId":"ed-2","baseVersionId":%q}`, appliedDoc1.VersionID),
		http.StatusAccepted, &edit2)
	for {
		reqJSON(http.MethodGet, editBase2+"/"+edit2.EditID, "", http.StatusOK, &edit2)
		if edit2.Status == taskSucceeded {
			break
		}
		if edit2.Status != taskQueued && edit2.Status != taskRunning {
			t.Fatalf("edit2 failed: %+v", edit2)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var appliedDoc2 WorkspaceDocument
	reqJSON(http.MethodPost, editBase2+"/"+edit2.EditID+"/apply", "", http.StatusOK, &appliedDoc2)

	var recheck2 FindingRecheck
	for {
		reqJSON(http.MethodGet, editBase2+"/"+edit2.EditID+"/recheck", "", http.StatusOK, &recheck2)
		if recheck2.Status == taskSucceeded {
			break
		}
		if recheck2.Status != taskQueued && recheck2.Status != taskRunning {
			t.Fatalf("recheck2 failed: %+v", recheck2)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var msTicketsFinal struct {
		Items []executor.RevisionTicket `json:"items"`
	}
	reqJSON(http.MethodGet, projectPath+"/revision-tickets?reviewRunId="+startedMS.ReviewID, "", http.StatusOK, &msTicketsFinal)
	msByNum = map[int]executor.RevisionTicket{}
	for _, tk := range msTicketsFinal.Items {
		msByNum[tk.FindingNumber] = tk
	}
	if msByNum[1].RecheckStatus != "blocked" {
		t.Fatalf("expected finding #1 UNVERIFIABLE recheck to report 'blocked', got %+v", msByNum[1])
	}
	if msByNum[2].RecheckStatus != "verified" {
		t.Fatalf("expected finding #2 RESOLVED recheck to report 'verified', got %+v", msByNum[2])
	}
}
