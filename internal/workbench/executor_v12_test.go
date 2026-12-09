package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

func newTestV12Workbench(t *testing.T) (*Store, *ExecutorBridge, http.Handler, string) {
	t.Helper()
	dataDir := t.TempDir()
	// Create isolated temp .agents directory so lesson promotion never mutates repo files.
	agentsDir := filepath.Join(t.TempDir(), ".agents")
	skillDir := filepath.Join(agentsDir, "skills", "section-drafting")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# Section Drafting\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(agentsDir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "rules", "AGENTS.md"), []byte("# Core Rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	bridge, err := NewExecutorBridge(store, dataDir, agentsDir, "http://127.0.0.1:18080")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	store.SetExecutorBridge(bridge)

	handler := NewHandler(store, nil, HandlerConfig{ExecutorBridge: bridge})
	return store, bridge, handler, agentsDir
}

func v12Req(method, path, body string) *http.Request {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, rdr)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestV12ExecutorEndpointsAndWordTrackChangesExport(t *testing.T) {
	ctx := t.Context()
	store, _, handler, agentsDir := newTestV12Workbench(t)

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "v12-init-proj",
		Title:      "复杂网络级联鲁棒性研究",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. GET /api/v1/executor/status
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/executor/status?projectId="+project.ProjectID, ""))
	if res.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/executor/status = %d: %s", res.Code, res.Body.String())
	}
	var statusResp struct {
		Runtime struct {
			Components []struct {
				ID    string `json:"id"`
				Ready bool   `json:"ready"`
			} `json:"components"`
		} `json:"runtime"`
		Routes []ccswitch.RoleRoute `json:"routes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if len(statusResp.Runtime.Components) != 4 {
		t.Fatalf("expected 4 runtime components, got %d", len(statusResp.Runtime.Components))
	}
	if len(statusResp.Routes) != 7 {
		t.Fatalf("expected 7 default role routes (6+1 deep_execute), got %d", len(statusResp.Routes))
	}
	if strings.Contains(res.Body.String(), "/Users/") || strings.Contains(res.Body.String(), "/var/folders/") {
		t.Fatalf("executor status leaked host filesystem path: %s", res.Body.String())
	}

	// 2. CC-Switch profile CRUD + live probe against local httptest server
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-6"}]}`))
	}))
	defer probeSrv.Close()

	upsertBody := `{"action":"upsert","profile":{"id":"test-claude-profile","appType":"claude","name":"Test Claude Relay","baseUrl":"` + probeSrv.URL + `","apiKey":"test-token-alpha-1234","model":"claude-sonnet-4-6"}}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/ccswitch/profiles", upsertBody))
	if res.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ccswitch/profiles upsert = %d: %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "test-token-alpha-1234") {
		t.Fatalf("profile response must mask apiKey, got raw secret: %s", res.Body.String())
	}

	probeBody := `{"action":"probe","appType":"claude","profileId":"test-claude-profile"}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/ccswitch/profiles", probeBody))
	if res.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ccswitch/profiles probe = %d: %s", res.Code, res.Body.String())
	}
	var probeOut struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &probeOut); err != nil || !probeOut.OK {
		t.Fatalf("expected probe ok=true, got %s", res.Body.String())
	}

	// 2b. Verify strict .provena/ host isolation: import_host, set_shared_host, and activate-host are 403 forbidden;
	// activate-isolated writes strictly into .provena/homes/claude/settings.json.
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/ccswitch/profiles", `{"action":"import_host"}`))
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "HOST_ISOLATION_ENFORCED") {
		t.Fatalf("expected 403 HOST_ISOLATION_ENFORCED on import_host, got %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/ccswitch/activate-host", `{"appType":"claude","profileId":"test-claude-profile"}`))
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "HOST_ISOLATION_ENFORCED") {
		t.Fatalf("expected 403 HOST_ISOLATION_ENFORCED on activate-host, got %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/ccswitch/activate-isolated", `{"appType":"claude","profileId":"test-claude-profile"}`))
	if res.Code != http.StatusOK {
		t.Fatalf("expected 200 on activate-isolated, got %d: %s", res.Code, res.Body.String())
	}

	// 3. PUT & GET /api/v1/executor/routing (project-scoped override including deep_execute)
	routeBody := `{"scope":"` + project.ProjectID + `","routes":[{"role":"deep_execute","engine":"claude-cli","profileId":"test-claude-profile","maxTurns":28,"allowWebSearch":true,"enablePeerMcp":true}]}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPut, "/api/v1/executor/routing", routeBody))
	if res.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/executor/routing = %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/executor/routing?projectId="+project.ProjectID, ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"maxTurns":28`) {
		t.Fatalf("GET /api/v1/executor/routing did not return project override: %d %s", res.Code, res.Body.String())
	}

	// 4. GET/PUT /api/v1/projects/{id}/blackboard + drift check
	bbPayload := `{"notation_table":[{"symbol":"N","meaning":"节点数","firstSection":"2.1"},{"symbol":"Q","meaning":"模块度"}],"locked_terms":[{"canonical":"配置模型","english":"Configuration Model","forbiddenVariants":["随机重构模型"]}],"canonical_metrics":[{"label":"Q_obs","value":"0.482","unit":"modularity","claimId":"C1"}]}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPut, "/api/v1/projects/"+project.ProjectID+"/blackboard", bbPayload))
	if res.Code != http.StatusOK {
		t.Fatalf("PUT blackboard = %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/blackboard", ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"Configuration Model"`) {
		t.Fatalf("GET blackboard unexpected: %d %s", res.Code, res.Body.String())
	}

	// 5. GET/PATCH /api/v1/projects/{id}/hitl-mode
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPatch, "/api/v1/projects/"+project.ProjectID+"/hitl-mode", `{"hitlMode":"step-by-step"}`))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"step-by-step"`) {
		t.Fatalf("PATCH hitl-mode = %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPatch, "/api/v1/projects/"+project.ProjectID+"/hitl-mode", `{"hitlMode":"invalid-mode"}`))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid hitlMode, got %d", res.Code)
	}

	// 6. POST /api/v1/projects/{id}/export/docx-diff (pure-Go OOXML Track Changes)
	v1Doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/draft.md", "", "# 摘要\n\n原始结论强调绝对最优性。\n")
	if err != nil {
		t.Fatal(err)
	}
	v2Doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/draft.md", v1Doc.SHA256, "# 摘要\n\n修订结论在控制零模型基线后报告显著统计提升。\n")
	if err != nil {
		t.Fatal(err)
	}
	// Seed a revision ticket to verify comments.xml attachment.
	if err := store.saveRevisionTickets(ctx, project.ProjectID, "rev-run-1", []executor.RevisionTicket{{
		TicketID:      "tk-1",
		FindingNumber: 1,
		LineStart:     3,
		LineEnd:       3,
		Category:      TicketProseOnly,
		Finding:       "过度绝对表述",
		Suggestion:    "限定条件边界并补零模型对照",
		RecheckStatus: "open",
	}}); err != nil {
		t.Fatal(err)
	}

	diffReq := `{"oldVersionId":"` + v1Doc.VersionID + `","newVersionId":"` + v2Doc.VersionID + `","reviewRunId":"rev-run-1","title":"复杂网络修订稿"}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/export/docx-diff", diffReq))
	if res.Code != http.StatusOK {
		t.Fatalf("POST export/docx-diff = %d: %s", res.Code, res.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
	if err != nil {
		t.Fatalf("docx-diff is not valid zip: %v", err)
	}
	var docXML, commentsXML string
	for _, f := range zr.File {
		rc, _ := f.Open()
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		if f.Name == "word/document.xml" {
			docXML = string(raw)
		}
		if f.Name == "word/comments.xml" {
			commentsXML = string(raw)
		}
	}
	if !strings.Contains(docXML, "<w:ins ") || !strings.Contains(docXML, "<w:del ") {
		t.Fatalf("expected w:ins and w:del in document.xml, got: %s", docXML)
	}
	if !strings.Contains(commentsXML, "过度绝对表述") {
		t.Fatalf("expected review ticket comment in word/comments.xml, got: %s", commentsXML)
	}

	// 7. Lessons learned record -> GET -> human-approved promote to global Skill
	if err := store.recordProjectLesson(ctx, project.ProjectID, LessonEntry{
		Step:    "section-drafting",
		Trigger: "幂律拟合缺少似然比检验",
		Fix:     "在正文表格同时报告 CSN KS-p 与对数正态 R/p 值",
	}); err != nil {
		t.Fatal(err)
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/lessons", ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "幂律拟合缺少似然比检验") {
		t.Fatalf("GET lessons unexpected: %d %s", res.Code, res.Body.String())
	}
	promoteBody := `{"targetSkill":"section-drafting","title":"幂律声明双检验规则","ruleBody":"凡声称无标度分布，必须同时给出 KS-p 与对数正态似然比检验。"}`
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/lessons/promote", promoteBody))
	if res.Code != http.StatusOK {
		t.Fatalf("POST lessons/promote = %d: %s", res.Code, res.Body.String())
	}
	promotedSkill, err := os.ReadFile(filepath.Join(agentsDir, "skills", "section-drafting", "SKILL.md"))
	if err != nil || !strings.Contains(string(promotedSkill), "幂律声明双检验规则") {
		t.Fatalf("promoted lesson not written to target SKILL.md: %v / %s", err, string(promotedSkill))
	}

	// 8. Delete test profile cleanly
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodDelete, "/api/v1/ccswitch/profiles/claude/test-claude-profile", ""))
	if res.Code != http.StatusOK {
		t.Fatalf("DELETE profile = %d: %s", res.Code, res.Body.String())
	}
}

func TestV12SameModelBlindReviewWarningAndExplicitWaiver(t *testing.T) {
	ctx := t.Context()
	store, bridge, handler, _ := newTestV12Workbench(t)

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "adv-proj",
		Title:      "异构盲审告警测试",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Configure a profile with model "claude-sonnet-4-6" and route blind_review to it.
	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:      "same-model-claude",
		AppType: ccswitch.AppClaude,
		Name:    "Same Model Claude",
		BaseURL: "http://127.0.0.1:9999",
		APIKey:  "test-key-adv-9999",
		Model:   "claude-sonnet-4-6",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.upsertRoleRoutes(ctx, project.ProjectID, []ccswitch.RoleRoute{{
		Role:      executor.RoleBlindReview,
		Engine:    executor.EngineClaudeCLI,
		ProfileID: "same-model-claude",
		MaxTurns:  6,
	}}); err != nil {
		t.Fatal(err)
	}

	// Save manuscript and stamp generator_model = "claude-sonnet-4-6".
	doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/manuscript.md", "", "# Title\n\nBody text.\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.setWorkspaceGeneratorModel(ctx, doc.VersionID, "claude-sonnet-4-6"); err != nil {
		t.Fatal(err)
	}

	// A. Manuscript review without waive -> 409 SAME_MODEL_ADVERSARIAL_WARNING
	reviewURL := "/api/v1/projects/" + project.ProjectID + "/files/versions/" + doc.VersionID + "/reviews"
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, reviewURL, `{"target":"审稿目标：顶刊标准"}`))
	if res.Code != http.StatusConflict {
		t.Fatalf("expected 409 SAME_MODEL_ADVERSARIAL_WARNING, got %d: %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "SAME_MODEL_ADVERSARIAL_WARNING") || !strings.Contains(res.Body.String(), `"canWaive":true`) {
		t.Fatalf("unexpected 409 payload: %s", res.Body.String())
	}

	// B. Re-submit with waiveAdversarial: true -> allowed (202 Accepted) and stamped [same_model_waived]
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, reviewURL, `{"target":"审稿目标：顶刊标准","waiveAdversarial":true}`))
	if res.Code != http.StatusAccepted && res.Code != http.StatusCreated && res.Code != http.StatusOK {
		t.Fatalf("expected waived review to succeed, got %d: %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "[same_model_waived]") {
		t.Fatalf("expected waived review target to record [same_model_waived], got: %s", res.Body.String())
	}

	// C. Automatic review without waive -> 409 SAME_MODEL_ADVERSARIAL_WARNING
	autoURL := "/api/v1/projects/" + project.ProjectID + "/files/versions/" + doc.VersionID + "/automatic-reviews"
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, autoURL, `{"requestId":"auto-rev-1","target":"自动审修","maxRounds":2,"targetScore":8}`))
	if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "SAME_MODEL_ADVERSARIAL_WARNING") {
		t.Fatalf("expected 409 on automatic-reviews without waive, got %d: %s", res.Code, res.Body.String())
	}

	// D. Automatic review with waiveAdversarial: true -> allowed
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, autoURL, `{"requestId":"auto-rev-2","target":"自动审修","maxRounds":2,"targetScore":8,"waiveAdversarial":true}`))
	if res.Code != http.StatusAccepted && res.Code != http.StatusCreated && res.Code != http.StatusOK {
		t.Fatalf("expected waived automatic review to succeed, got %d: %s", res.Code, res.Body.String())
	}
}

func TestV12CopilotDefaultsToReadOnlyCLISandboxAndStreamsTraces(t *testing.T) {
	ctx := t.Context()
	store, bridge, handler, _ := newTestV12Workbench(t)

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "copilot-ro-proj",
		Title:      "右侧副驾驶只读沙箱验证",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/sec1.md", "", "# Introduction\n\nInitial manuscript.\n"); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var capturedSpec executor.TaskSpec
	bridge.MockRuntime = &executor.MockAdapter{
		RunFunc: func(ctx context.Context, spec executor.TaskSpec, emit func(executor.ExecEvent)) (executor.ExecResult, error) {
			mu.Lock()
			capturedSpec = spec
			mu.Unlock()
			emit(executor.ExecEvent{Kind: executor.EventThinking, Text: "Inspecting workspace files in read-only sandbox"})
			emit(executor.ExecEvent{Kind: executor.EventToolCall, ToolName: "Read", Text: "paper/sec1.md"})
			emit(executor.ExecEvent{Kind: executor.EventTextDelta, Text: "基于只读沙箱检索，`paper/sec1.md` 已核对完成且未修改任何正式文件。"})
			return executor.ExecResult{
				Deliverable:   "基于只读沙箱检索，`paper/sec1.md` 已核对完成且未修改任何正式文件。",
				ResolvedModel: "claude-sonnet-4-6",
				Engine:        executor.EngineClaudeCLI,
				Usage:         executor.UsageStats{InputTokens: 120, OutputTokens: 45, DurationMs: 38},
			}, nil
		},
	}

	// Send conversation turn via HTTP POST /api/v1/projects/{id}/turns
	turnBody := `{"requestId":"turn-ro-1","text":"帮我检查 paper/sec1.md 的主要结构并核对公开资料。"}`
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/turns", turnBody))
	if res.Code != http.StatusAccepted && res.Code != http.StatusOK {
		t.Fatalf("POST turns = %d: %s", res.Code, res.Body.String())
	}
	var turn Turn
	if err := json.Unmarshal(res.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}

	// Wait for background turn reply goroutine to finish.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		listed, err := store.listTurns(ctx, project.ProjectID, 0, 10)
		if err == nil && len(listed) > 0 && listed[0].Status == "COMPLETED" {
			turn = listed[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if turn.Status != "COMPLETED" {
		t.Fatalf("expected turn COMPLETED via MockRuntime, got status=%s msg=%s", turn.Status, turn.Message)
	}
	if !strings.Contains(turn.Answer, "未修改任何正式文件") {
		t.Fatalf("unexpected copilot reply: %q", turn.Answer)
	}

	mu.Lock()
	spec := capturedSpec
	mu.Unlock()
	// Locked decision #3: Copilot defaults to SandboxReadOnly with WebSearch enabled!
	if spec.Role != executor.RoleConversation {
		t.Fatalf("expected RoleConversation, got %q", spec.Role)
	}
	if spec.Sandbox != executor.SandboxReadOnly {
		t.Fatalf("expected SandboxReadOnly for Copilot, got %q", spec.Sandbox)
	}
	if !spec.AllowWebSearch {
		t.Fatalf("expected AllowWebSearch=true for Copilot (locked decision #2)")
	}

	// Verify executor_runs audit row and trace endpoint.
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/executor-runs", ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "conversation") {
		t.Fatalf("expected executor-runs audit record, got %d: %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/tasks/"+turn.TurnID+"/trace", ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Read") {
		t.Fatalf("expected task trace snapshot with tool_call Read, got %d: %s", res.Code, res.Body.String())
	}

	// Verify SSE trace stream delivers backlog events cleanly when cancelled.
	sseCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	sseRes := httptest.NewRecorder()
	sseReq := v12Req(http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/tasks/"+turn.TurnID+"/trace?stream=1", "").WithContext(sseCtx)
	handler.ServeHTTP(sseRes, sseReq)
	if !strings.Contains(sseRes.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream header, got %q", sseRes.Header().Get("Content-Type"))
	}
	if !strings.Contains(sseRes.Body.String(), "event: tool_call") {
		t.Fatalf("expected SSE backlog tool_call event, got %s", sseRes.Body.String())
	}
}

func TestV12RevisionTicketsAntiFabricationAndSmartPauseAndComponents(t *testing.T) {
	ctx := t.Context()
	store, _, handler, _ := newTestV12Workbench(t)

	// 1. FAROS compileRevisionTickets + anti-fabrication prose-only guard
	findings := []reviewFinding{
		{Number: 1, Line: 3, Quote: "第 1 段", Finding: "引言过渡生硬", Suggestion: "压缩首段并增加动机衔接"},
		{Number: 2, Line: 12, Quote: "Table 1", Finding: "缺少配置模型零模型对照实验", Suggestion: "补充 1000 次零模型实验并重算 z-score"},
		{Number: 3, Line: 25, Quote: "结论部分", Finding: "存在过度断言", Suggestion: "收缩主张并限定边界"},
	}
	tickets := compileRevisionTickets(findings)
	if len(tickets) != 3 {
		t.Fatalf("expected 3 compiled revision tickets, got %d", len(tickets))
	}
	if tickets[0].Category != TicketProseOnly || tickets[1].Category != TicketRerunExperiment || tickets[2].Category != TicketUpdateContractLedger {
		t.Fatalf("unexpected ticket classification: %+v", tickets)
	}

	// Anti-fabrication guard: editing prose is allowed; mutating Markdown table numbers is blocked!
	proseOnlyTickets := []executor.RevisionTicket{tickets[0], tickets[2]}
	before := "# Results\n\nOur method performs well.\n\n| Model | F1 | AUC |\n| --- | --- | --- |\n| Ours | 0.812 | 0.901 |\n"
	okAfter := "# Results\n\nUnder the null-model control, our method demonstrates consistent gains.\n\n| Model | F1 | AUC |\n| --- | --- | --- |\n| Ours | 0.812 | 0.901 |\n"
	if err := validateProseOnlyRevision(before, okAfter, proseOnlyTickets); err != nil {
		t.Fatalf("valid prose-only edit was rejected: %v", err)
	}
	badAfter := "# Results\n\nOur method performs well.\n\n| Model | F1 | AUC |\n| --- | --- | --- |\n| Ours | 0.945 | 0.991 |\n"
	if err := validateProseOnlyRevision(before, badAfter, proseOnlyTickets); err == nil {
		t.Fatalf("expected anti-fabrication guard to reject altered table metrics in prose_only revision")
	}

	// 2. SmartPause rules across 3 HITL modes
	if dec := evaluateSmartPause(hitlCoPilot, SmartPauseSignal{IsHardCheckpoint: true}); !dec.ShouldPause {
		t.Fatalf("co-pilot mode should pause at hard human checkpoints")
	}
	if dec := evaluateSmartPause(hitlStepByStep, SmartPauseSignal{}); !dec.ShouldPause {
		t.Fatalf("step-by-step mode must always pause")
	}
	for name, sig := range map[string]SmartPauseSignal{
		"repair_failed":  {ConsecutiveRepairFailures: 2},
		"refuted_claims": {RefutedCoreClaims: 1},
		"stalled_review": {StalledReviewRounds: 2},
		"budget_cap":     {BudgetCapReached: true},
	} {
		if dec := evaluateSmartPause(hitlGateAuto, sig); !dec.ShouldPause || dec.ReasonCode == "" {
			t.Fatalf("gate-auto should SmartPause on %s, got %+v", name, dec)
		}
	}
	if dec := evaluateSmartPause(hitlGateAuto, SmartPauseSignal{}); dec.ShouldPause {
		t.Fatalf("gate-auto should continue smoothly when no SmartPause trigger fires, got %+v", dec)
	}

	// 3. WorkspaceComponents reports 10 items (6 legacy + 4 runtime.*) when ExecutorBridge != nil
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, v12Req(http.MethodPost, workspaceComponentCheckPath, ""))
	if res.Code != http.StatusOK {
		t.Fatalf("workspace components = %d: %s", res.Code, res.Body.String())
	}
	var report workspaceComponentReport
	if err := json.Unmarshal(res.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Components) != 10 {
		t.Fatalf("expected 10 components (6 legacy + 4 runtime.*), got %d: %+v", len(report.Components), report.Components)
	}

	// 4. Schema version check
	var ver int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&ver); err != nil || ver != 73 {
		t.Fatalf("expected SQLite user_version=73, got %d (%v)", ver, err)
	}
}
