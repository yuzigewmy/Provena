package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"research-agent/internal/inference"
)

func TestClaimLedgerParsingAndPaperCheckDiagnostics(t *testing.T) {
	ledgerMD := strings.Join([]string{
		"# 主张-证据账本",
		"",
		"| Claim ID | 核心主张 | 支撑证据 | 数值与不确定性 | 适用边界与反例 | 对应图表 | 状态 |",
		"| --- | --- | --- | --- | --- | --- | --- |",
		"| C1 | 方案显著降低延迟 | `data/run1.csv` v1 L12 | -18.2% ± 1.1% | 仅限小批量 | 图 1 | 已证 |",
		"| C2 | 泛化到跨领域 | 待补 | 待补 | 待补 | 图 3 | 已证 |",
		"| C3 | 稀疏剪枝有效 | `exp/pruning.md` | -2.1% | 高稀疏度退化 | 表 1 | 部分成立 |",
		"| C4 | 零样本优于微调 | `exp/zero.csv` | -9.5% | 已被反例推翻 | 无 | 已推翻 |",
		"| C5 | 内存减半 | 待补 | 待补 | 待补 | 表 2 | 待证 |",
		"| 待补充 | 模板占位行 | | | | | 待证 |",
		"```markdown",
		"| C99 | 围栏示例不计入 | 无 | 无 | 无 | 无 | 已证 |",
		"```",
	}, "\n")

	parsed := parseClaimLedgerMarkdown(ledgerMD)
	if parsed.Total != 5 || parsed.Verified != 2 || parsed.Pending != 1 || parsed.Partial != 1 || parsed.Refuted != 1 {
		t.Fatalf("unexpected ledger counts: %+v", parsed)
	}
	if parsed.UnverifiedEvidenceCount != 1 || len(parsed.Issues) != 1 || parsed.Issues[0].ClaimID != "C2" {
		t.Fatalf("expected C2 unverified evidence issue, got: %+v", parsed.Issues)
	}

	manuscript := strings.Join([]string{
		"# 测试论文",
		"",
		"### 跳过二级标题的引言",
		"正文引用了图 1，但本文首次证明该方法在所有场景下彻底解决难题。",
		"",
		"## 摘要",
		"简述研究目标与主要结论。",
		"",
		"## 方法",
		"图 1：系统框架",
		"图 3：跳号且未被正文引用的消融图",
		"",
		"## 结论",
		"总结实验发现。",
		"",
		"## 局限",
		"仅在受限数据集评测。",
		"",
		"## AI 使用披露",
		"使用工具辅助文字核对。",
	}, "\n")

	parsed.Path = claimLedgerPath
	report := paperCheckDetailedWithEvidenceAndLedger(manuscript, "final", map[string]bool{}, nil, &parsed)
	wantRules := map[string]bool{
		"heading_level_jump":      false,
		"caption_sequence_gap":    false,
		"caption_unreferenced":    false,
		"overclaim_warning":       false,
		"claim_ledger_unverified": false,
		"claim_ledger_pending":    false,
	}
	for _, d := range report.Diagnostics {
		if _, ok := wantRules[d.Rule]; ok {
			wantRules[d.Rule] = true
		}
	}
	for rule, found := range wantRules {
		if !found {
			t.Fatalf("expected diagnostic rule %q in report, got: %+v", rule, report.Diagnostics)
		}
	}
	if report.ClaimLedger == nil || report.ClaimLedger.Total != 5 {
		t.Fatalf("expected claim ledger attached to check report: %+v", report.ClaimLedger)
	}
	if !strings.Contains(report.Markdown, "主张-证据账本") {
		t.Fatalf("expected claim ledger summary in check markdown:\n%s", report.Markdown)
	}
}

func TestProjectMemorySummaryIncludesClaimLedgerAndMethodologyIsolation(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	projectA, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-method-a",
		Title:      "项目 A",
		TemplateID: "full_research",
	})
	if err != nil {
		t.Fatal(err)
	}
	projectB, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-method-b",
		Title:      "项目 B",
		TemplateID: "full_research",
	})
	if err != nil {
		t.Fatal(err)
	}

	ledgerA := "| Claim ID | 主张 | 证据 | 数值 | 边界 | 图表 | 状态 |\n| --- | --- | --- | --- | --- | --- | --- |\n| C1 | 主张一 | `exp.csv` | +5% | 样本 A | 图 1 | 已证 |\n"
	if _, err := store.saveWorkspaceDocument(ctx, projectA.ProjectID, claimLedgerPath, "", ledgerA); err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(ctx, projectA.ProjectID, redTeamPremortemPath, "", "# 红队预演\n反例 1。\n"); err != nil {
		t.Fatal(err)
	}
	paperDoc, err := store.saveWorkspaceDocument(ctx, projectA.ProjectID, "paper/main.md", "", "# 论文\n\n## 摘要\n内容。\n")
	if err != nil {
		t.Fatal(err)
	}

	handler := NewHandler(store, nil, HandlerConfig{})

	// Project A sees its claim ledger and methodology docs.
	recA := httptest.NewRecorder()
	handler.ServeHTTP(recA, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+projectsPath+"/"+projectA.ProjectID+"/memory-summary", nil))
	if recA.Code != http.StatusOK {
		t.Fatalf("memory-summary A status = %d: %s", recA.Code, recA.Body)
	}
	var memA ProjectMemorySummary
	if err := json.Unmarshal(recA.Body.Bytes(), &memA); err != nil {
		t.Fatal(err)
	}
	if memA.ClaimLedger == nil || memA.ClaimLedger.Total != 1 || memA.ClaimLedger.Verified != 1 {
		t.Fatalf("unexpected project A claim ledger: %+v", memA.ClaimLedger)
	}
	foundLedgerDoc, foundRedTeamDoc := false, false
	for _, mf := range memA.MethodologyFiles {
		if mf.Path == claimLedgerPath && mf.Present {
			foundLedgerDoc = true
		}
		if mf.Path == redTeamPremortemPath && mf.Present {
			foundRedTeamDoc = true
		}
	}
	if !foundLedgerDoc || !foundRedTeamDoc {
		t.Fatalf("expected methodology files present in project A: %+v", memA.MethodologyFiles)
	}

	// Project B must NOT see project A's claim ledger or methodology files.
	recB := httptest.NewRecorder()
	handler.ServeHTTP(recB, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+projectsPath+"/"+projectB.ProjectID+"/memory-summary", nil))
	if recB.Code != http.StatusOK {
		t.Fatalf("memory-summary B status = %d: %s", recB.Code, recB.Body)
	}
	var memB ProjectMemorySummary
	if err := json.Unmarshal(recB.Body.Bytes(), &memB); err != nil {
		t.Fatal(err)
	}
	if memB.ClaimLedger != nil {
		t.Fatalf("project A claim ledger leaked into project B: %+v", memB.ClaimLedger)
	}
	for _, mf := range memB.MethodologyFiles {
		if mf.Present {
			t.Fatalf("project A methodology file leaked into project B: %+v", mf)
		}
	}

	// HTTP paper check on project A automatically picks up project A's claim ledger.
	recCheck := httptest.NewRecorder()
	reqCheck := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"http://127.0.0.1"+projectsPath+"/"+projectA.ProjectID+"/files/versions/"+paperDoc.VersionID+"/check",
		strings.NewReader(`{"stage":"final"}`))
	reqCheck.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recCheck, reqCheck)
	if recCheck.Code != http.StatusOK {
		t.Fatalf("paper check A status = %d: %s", recCheck.Code, recCheck.Body)
	}
	var chk paperCheckReport
	if err := json.Unmarshal(recCheck.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	if chk.ClaimLedger == nil || chk.ClaimLedger.Verified != 1 {
		t.Fatalf("expected project A claim ledger in check HTTP response: %+v", chk.ClaimLedger)
	}
}

func TestManuscriptReviewMultiPerspectiveGuidance(t *testing.T) {
	var mu sync.Mutex
	var capturedSystemPrompt string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []inference.Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		mu.Lock()
		if len(input.Messages) > 0 {
			capturedSystemPrompt = input.Messages[0].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		payload := `{"score":76,"recommendation":"REVISE","summary":"统计前提需补充。","findings":[{"line":3,"quote":"样本量为 12。","severity":"major","finding":"样本量过小未做功效分析","suggestion":"补充统计功效或缩小推论边界"}]}`
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", payload)
	}))
	defer upstream.Close()

	model, err := inference.New(inference.Config{BaseURL: upstream.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "req-persp",
		Title:      "多视角评审测试",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper.md", "", "# 实验研究\n\n样本量为 12。")
	if err != nil {
		t.Fatal(err)
	}

	handler := NewHandler(store, nil, HandlerConfig{Model: model, ReviewModelName: "fixture-review"})
	baseURL := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID + "/files/versions/" + doc.VersionID + "/reviews"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, baseURL, strings.NewReader(`{"target":"[视角:方法与统计] IEEE TNNLS"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create perspective review status = %d: %s", rec.Code, rec.Body)
	}
	var created manuscriptReview
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(4 * time.Second)
	var done manuscriptReview
	for {
		getRec := httptest.NewRecorder()
		handler.ServeHTTP(getRec, httptest.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/"+created.ReviewID, nil))
		if getRec.Code != http.StatusOK {
			t.Fatalf("get review status = %d", getRec.Code)
		}
		if err := json.Unmarshal(getRec.Body.Bytes(), &done); err != nil {
			t.Fatal(err)
		}
		if done.Status == taskSucceeded {
			break
		}
		if (done.Status != taskQueued && done.Status != taskRunning) || time.Now().After(deadline) {
			t.Fatalf("unexpected review status: %+v", done)
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	sysPrompt := capturedSystemPrompt
	mu.Unlock()
	if !strings.Contains(sysPrompt, "方法与统计") || !strings.Contains(sysPrompt, "数据泄露") {
		t.Fatalf("perspective guidance was not injected into system prompt: %s", sysPrompt)
	}
	if !strings.Contains(done.Report, "- 审稿视角：方法与统计盲审") {
		t.Fatalf("report missing perspective header:\n%s", done.Report)
	}
}
