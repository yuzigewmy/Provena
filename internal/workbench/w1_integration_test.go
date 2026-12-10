package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

func setupHermeticExecutorStore(t *testing.T) (*Store, http.Handler) {
	t.Helper()
	root := t.TempDir()
	wsDir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := Open(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fakeRuntimeDir := filepath.Join(root, "fake-runtime")
	writeRT := func(rel, body string) (string, int64) {
		p := filepath.Join(fakeRuntimeDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		b := []byte(body)
		if err := os.WriteFile(p, b, 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:]), int64(len(b))
	}
	nSHA, nSz := writeRT("node/node.exe", "node-bin")
	clSHA, clSz := writeRT("claude-cli/cli.js", "claude-js")
	cxSHA, cxSz := writeRT("codex-cli/codex.exe", "codex-bin")
	ccSHA, ccSz := writeRT("cc-switch/cc-switch.exe", "ccswitch-bin")
	manifest := executor.RuntimeManifest{
		SchemaVersion: 1,
		GeneratedAt:   "2026-12-10T00:00:00Z",
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		Components: map[string]executor.ManifestComponent{
			executor.ComponentNode:      {ID: "node", Version: "22.20.0", Entry: "node/node.exe", SHA256: nSHA, Bytes: nSz},
			executor.ComponentClaudeCLI: {ID: "claude-cli", Version: "2.0.76", Entry: "claude-cli/cli.js", Runner: "node", SHA256: clSHA, Bytes: clSz},
			executor.ComponentCodexCLI:  {ID: "codex-cli", Version: "0.46.0", Entry: "codex-cli/codex.exe", SHA256: cxSHA, Bytes: cxSz},
			executor.ComponentCCSwitch:  {ID: "cc-switch", Version: "1.2.0", Entry: "cc-switch/cc-switch.exe", SHA256: ccSHA, Bytes: ccSz},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(fakeRuntimeDir, executor.ManifestFilename), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}

	fakeHome := filepath.Join(root, "fake-home")
	repoAgentsDir := filepath.Clean(filepath.Join("..", "..", ".agents"))
	store.ConfigureRuntimePaths(fakeRuntimeDir, repoAgentsDir)
	store.SetCCSwitchHostOverrides(fakeHome, filepath.Join(fakeHome, ".cc-switch", "cc-switch.db"))

	handler := NewHandler(store, nil, HandlerConfig{})
	isCurrent := true
	for _, p := range []ccswitch.UpsertProfileInput{
		{ID: "cl-main", AppType: ccswitch.AppClaude, Name: "Claude Main", BaseURL: "https://api.anthropic.example", APIKey: "tok-anthropic-demo", Model: "claude-sonnet-4-5", IsCurrent: &isCurrent},
		{ID: "cx-critic", AppType: ccswitch.AppCodex, Name: "Codex Critic", BaseURL: "https://api.openai.example/v1", APIKey: "tok-openai-demo", Model: "gpt-5.3-codex", IsCurrent: &isCurrent},
	} {
		rec := doTestJSON(t, handler, http.MethodPost, "/api/v1/ccswitch/profiles", p)
		if rec.Code != http.StatusOK {
			t.Fatalf("upsert profile %s failed (%d): %s", p.ID, rec.Code, rec.Body.String())
		}
	}

	// Bind all primary roles to EngineMock backed by authenticated CC-Switch profiles, with HandlerConfig{Model: nil}.
	allowWeb := true
	denyWeb := false
	if _, err := store.SaveExecutorRouting(t.Context(), "", []UpsertRoutingSlotInput{
		{Role: executor.RoleWorkflowExecute, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 12, AllowWebSearch: &allowWeb},
		{Role: executor.RoleConversation, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 8, AllowWebSearch: &allowWeb},
		{Role: executor.RoleBlindReview, Engine: executor.EngineMock, AppType: ccswitch.AppCodex, CCSwitchProfileID: "cx-critic", MaxTurns: 10, AllowWebSearch: &allowWeb},
		{Role: executor.RoleRevision, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 12, AllowWebSearch: &allowWeb},
		{Role: executor.RoleSelectionEdit, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 1, AllowWebSearch: &denyWeb},
	}); err != nil {
		t.Fatal(err)
	}

	return store, handler
}

func doTestJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestW1WorkflowGateAutoSmartPauseTraceAndCopilotReadOnlySandbox(t *testing.T) {
	store, handler := setupHermeticExecutorStore(t)
	rt, err := store.ExecutorRuntime()
	if err != nil {
		t.Fatal(err)
	}

	var sawReadOnlyCopilot atomic.Bool
	var copilotSawWorkspaceFile atomic.Bool

	rt.RegisterAdapter(executor.NewMockAdapter(func(ctx context.Context, inv executor.AdapterInvocation, emit func(executor.ExecEvent)) (executor.AdapterOutput, error) {
		spec := inv.Spec
		sbx := inv.Sandbox
		if emit != nil {
			emit(executor.ExecEvent{Kind: executor.EventToolCall, ToolName: "Read", ToolInput: "workspace/notes.md"})
		}
		if spec.Role == executor.RoleConversation {
			if spec.Sandbox == executor.SandboxReadOnly {
				sawReadOnlyCopilot.Store(true)
			}
			if raw, rErr := os.ReadFile(filepath.Join(sbx.WorkspaceDir, "notes.md")); rErr == nil && strings.Contains(string(raw), "实验原始观察") {
				copilotSawWorkspaceFile.Store(true)
			}
			replyText := "我已在只读沙箱核对 workspace/notes.md，下面为您整理聚焦研究任务建议。\n" +
				copilotProposalFencePrefix + "\n" +
				`{"instruction":"梳理实验原始观察中的核心边界条件"}` + "\n" +
				copilotProposalFenceSuffix
			return executor.AdapterOutput{
				FinalText:    replyText,
				SessionID:    "sess_conv_1",
				NumTurns:     2,
				InputTokens:  320,
				CachedTokens: 120,
				OutputTokens: 95,
			}, nil
		}
		// Workflow execution deliverable
		deliverable := "# 阶段研究交付物\n\n## 摘要\n本研究建立了双平面执行架构的实证分析框架。\n\n## 引言\n针对上下文污染问题展开系统检验。\n\n## 方法\n采用隔离沙箱与交叉门禁。\n\n## 结论\n双平面架构显著降低了引用幻觉。\n\n## 局限\n仍受限于公开元数据覆盖率。\n\n## AI 使用披露\n本文使用 Provena 辅助结构核查。\n"
		_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(deliverable), 0o600)
		if emit != nil {
			emit(executor.ExecEvent{Kind: executor.EventUsageDone, InputTokens: 500, CachedTokens: 200, OutputTokens: 180})
		}
		return executor.AdapterOutput{
			FinalText:    deliverable,
			SessionID:    "sess_wf_" + spec.RunID,
			NumTurns:     3,
			InputTokens:  500,
			CachedTokens: 200,
			OutputTokens: 180,
		}, nil
	}))

	// 1. Create a paper project with HandlerConfig{Model: nil}.
	createRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects", map[string]any{
		"requestId":  "req-w1-proj",
		"title":      "双平面架构测试项目",
		"templateId": "paper",
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create project failed (%d): %s", createRec.Code, createRec.Body.String())
	}
	var proj Project
	if err := json.Unmarshal(createRec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(t.Context(), proj.ProjectID, "notes.md", "", "实验原始观察：样本 n = 128。"); err != nil {
		t.Fatal(err)
	}

	// 2. Verify Copilot runs inside SandboxReadOnly and emits task proposal even with Model == nil.
	listTurnsRec := doTestJSON(t, handler, http.MethodGet, "/api/v1/projects/"+proj.ProjectID+"/turns", nil)
	if listTurnsRec.Code != http.StatusOK || !strings.Contains(listTurnsRec.Body.String(), `"modelConfigured":true`) {
		t.Fatalf("expected turns modelConfigured=true via CC-Switch, got %d: %s", listTurnsRec.Code, listTurnsRec.Body.String())
	}
	sendTurnRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/turns", map[string]any{
		"requestId": "req-copilot-1",
		"text":      "请读取 notes.md 并建议下一步研究任务",
		"mode":      "CONFIRM_STEPS",
	})
	if sendTurnRec.Code != http.StatusAccepted {
		t.Fatalf("send turn failed (%d): %s", sendTurnRec.Code, sendTurnRec.Body.String())
	}
	var turn Turn
	_ = json.Unmarshal(sendTurnRec.Body.Bytes(), &turn)
	if turn.Model != "claude-sonnet-4-5" {
		t.Fatalf("expected turn.Model=claude-sonnet-4-5, got %q", turn.Model)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		gotTurn, gErr := store.getTurn(t.Context(), proj.ProjectID, turn.TurnID)
		if gErr == nil && gotTurn.Status == "COMPLETED" {
			if gotTurn.ProposedTaskID == "" {
				t.Fatalf("expected Copilot read-only turn to create proposed task, got turn=%+v", gotTurn)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawReadOnlyCopilot.Load() || !copilotSawWorkspaceFile.Load() {
		t.Fatalf("expected Copilot to run in SandboxReadOnly with mounted workspace/notes.md (readOnly=%v sawFile=%v)",
			sawReadOnlyCopilot.Load(), copilotSawWorkspaceFile.Load())
	}

	// 3. Put project into `gate-auto` HITL mode, insert a refuted claim to verify SmartPause circuit breaker!
	hitlRec := doTestJSON(t, handler, http.MethodPut, "/api/v1/projects/"+proj.ProjectID+"/hitl", map[string]any{
		"mode": "gate-auto",
	})
	if hitlRec.Code != http.StatusOK {
		t.Fatalf("set HITL gate-auto failed (%d): %s", hitlRec.Code, hitlRec.Body.String())
	}

	// Start workflow through first 2 steps without refuted claims -> should auto-advance through range!
	wfInfoRec := doTestJSON(t, handler, http.MethodGet, "/api/v1/projects/"+proj.ProjectID+"/workflow", nil)
	if wfInfoRec.Code != http.StatusOK || !strings.Contains(wfInfoRec.Body.String(), `"modelConfigured":true`) {
		t.Fatalf("expected workflow modelConfigured=true, got %d: %s", wfInfoRec.Code, wfInfoRec.Body.String())
	}

	startWfRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow", map[string]any{
		"requestId":   "req-wf-start",
		"checkpoints": true,
	})
	if startWfRec.Code != http.StatusCreated {
		t.Fatalf("start workflow failed (%d): %s", startWfRec.Code, startWfRec.Body.String())
	}

	var completedRun WorkflowRun
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		r, rErr := store.latestWorkflow(t.Context(), proj.ProjectID)
		if rErr == nil && r.Status == workflowDone {
			completedRun = r
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if completedRun.Status != workflowDone {
		r, _ := store.latestWorkflow(t.Context(), proj.ProjectID)
		t.Fatalf("expected gate-auto mode to auto-advance checkpoints to COMPLETED, got status=%s steps=%+v", r.Status, r.Steps)
	}

	// Verify real-time CLI trace persisted for the executed workflow step task!
	var stepTaskID string
	for _, st := range completedRun.Steps {
		if st.ArtifactID != "" && st.Key == "manuscript" {
			stepTaskID = st.ArtifactID
			break
		}
	}
	if stepTaskID == "" {
		t.Fatalf("expected manuscript step artifact task ID, steps=%+v", completedRun.Steps)
	}
	traceRec := doTestJSON(t, handler, http.MethodGet, "/api/v1/projects/"+proj.ProjectID+"/tasks/"+stepTaskID+"/trace", nil)
	if traceRec.Code != http.StatusOK || !strings.Contains(traceRec.Body.String(), `"session_init"`) || !strings.Contains(traceRec.Body.String(), `"tool_call"`) {
		t.Fatalf("expected structured CLI trace events, got %d: %s", traceRec.Code, traceRec.Body.String())
	}

	// Verify saving workflow manuscript stamps `generator_model = claude-sonnet-4-5`!
	saveMsRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/workflow/"+completedRun.RunID+"/manuscript", nil)
	if saveMsRec.Code != http.StatusOK {
		t.Fatalf("save workflow manuscript failed (%d): %s", saveMsRec.Code, saveMsRec.Body.String())
	}
	var savedMs WorkspaceFile
	_ = json.Unmarshal(saveMsRec.Body.Bytes(), &savedMs)
	genModel, gErr := store.WorkspaceVersionGeneratorModel(t.Context(), proj.ProjectID, savedMs.VersionID)
	if gErr != nil || genModel != "claude-sonnet-4-5" {
		t.Fatalf("expected saved manuscript version generator_model=claude-sonnet-4-5, got %q (%v)", genModel, gErr)
	}

	// Now seed a refuted core claim into `project_claims` and start a second project run in `gate-auto` to verify SmartPause trips!
	createRec2 := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects", map[string]any{
		"requestId":  "req-w1-proj2",
		"title":      "SmartPause 熔断测试项目",
		"templateId": "paper",
	})
	var proj2 Project
	_ = json.Unmarshal(createRec2.Body.Bytes(), &proj2)
	doTestJSON(t, handler, http.MethodPut, "/api/v1/projects/"+proj2.ProjectID+"/hitl", map[string]any{"mode": "gate-auto"})
	refutedLedgerMD := "# 主张-证据账本\n\n" +
		"| Claim ID | 主张陈述 | 证据来源 | 指标/检验 | 适用边界 | 反例风险 | 状态 |\n" +
		"| --- | --- | --- | --- | --- | --- | --- |\n" +
		"| C1 | 单平面长对话零幻觉 | exp_01 | acc=61.2% | 长上下文 | 严重漂移 | REFUTED |\n"
	if _, err := store.saveWorkspaceDocument(t.Context(), proj2.ProjectID, claimLedgerPath, "", refutedLedgerMD); err != nil {
		t.Fatal(err)
	}
	doTestJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj2.ProjectID+"/workflow", map[string]any{
		"requestId": "req-wf-smartpause",
	})
	var pausedRun WorkflowRun
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		r, rErr := store.latestWorkflow(t.Context(), proj2.ProjectID)
		if rErr == nil && r.Status == workflowPaused {
			pausedRun = r
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pausedRun.Status != workflowPaused {
		r, _ := store.latestWorkflow(t.Context(), proj2.ProjectID)
		t.Fatalf("expected SmartPause to pause gate-auto workflow when core claim is refuted, got %s", r.Status)
	}
	hitlStatusRec := doTestJSON(t, handler, http.MethodGet, "/api/v1/projects/"+proj2.ProjectID+"/hitl", nil)
	if !strings.Contains(hitlStatusRec.Body.String(), `"smartPaused":true`) || !strings.Contains(hitlStatusRec.Body.String(), `"core_claim_refuted"`) {
		t.Fatalf("expected HITL state to report smartPaused=true & core_claim_refuted, got: %s", hitlStatusRec.Body.String())
	}
}

func TestW1AdversarialBlindReviewFAROSRevisionGateAndDocxTrackChangesExport(t *testing.T) {
	store, handler := setupHermeticExecutorStore(t)
	rt, err := store.ExecutorRuntime()
	if err != nil {
		t.Fatal(err)
	}

	// Create project and save initial manuscript stamped with `claude-sonnet-4-5`.
	createRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects", map[string]any{
		"requestId":  "req-w1-rev-proj",
		"title":      "盲审对抗与修订留痕测试",
		"templateId": "paper",
	})
	var proj Project
	_ = json.Unmarshal(createRec.Body.Bytes(), &proj)

	originalMD := "# 跨模型盲审实证手稿\n\n## 实验结果\n在基准测试集上，双平面架构准确率为 91.2%，显著优于基线。\n\n## 结论\n该方法完全证明了所有场景均零误差。\n"
	doc, err := store.saveWorkspaceDocument(t.Context(), proj.ProjectID, "manuscripts/draft.md", "", originalMD)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE workspace_versions SET generator_model = 'claude-sonnet-4-5' WHERE project_id = ? AND version_id = ?`,
		proj.ProjectID, doc.VersionID); err != nil {
		t.Fatal(err)
	}

	// Temporarily bind `blind_review` to the SAME model (`cl-main` -> `claude-sonnet-4-5`) to test 409 SAME_MODEL_REVIEW_WARNING + waiver!
	allowWeb := true
	if _, err := store.SaveExecutorRouting(t.Context(), proj.ProjectID, []UpsertRoutingSlotInput{
		{Role: executor.RoleBlindReview, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 8, AllowWebSearch: &allowWeb},
		{Role: executor.RoleRevision, Engine: executor.EngineMock, AppType: ccswitch.AppClaude, CCSwitchProfileID: "cl-main", MaxTurns: 10, AllowWebSearch: &allowWeb},
	}); err != nil {
		t.Fatal(err)
	}

	var revisionAttempt atomic.Int32
	rt.RegisterAdapter(executor.NewMockAdapter(func(ctx context.Context, inv executor.AdapterInvocation, emit func(executor.ExecEvent)) (executor.AdapterOutput, error) {
		spec := inv.Spec
		sbx := inv.Sandbox
		if spec.Role == executor.RoleBlindReview {
			// Single-round review (score 0..100) vs automatic review (score 1..10)
			if strings.Contains(spec.SystemContract, "100") || strings.Contains(spec.UserPrompt, "以下是本轮固定版本的稿件正文") {
				payload := `{"score":74,"recommendation":"REVISE","summary":"实验口径需补充显著性检验，结论存在绝对化表述。","findings":[` +
					`{"number":1,"line":4,"quote":"双平面架构准确率为 91.2%","severity":"major","finding":"缺少配对统计显著性检验与置信区间数据","suggestion":"补充运行统计检验脚本并报告真实统计检验结果"},` +
					`{"number":2,"line":7,"quote":"该方法完全证明了所有场景均零误差。","severity":"minor","finding":"结论绝对化夸大，超出当前实验样本边界","suggestion":"收敛表述为在当前基准测试集上显著降低了错误率"}` +
					`]}`
				_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(payload), 0o600)
				return executor.AdapterOutput{FinalText: payload, SessionID: "sess_rev_1", NumTurns: 1}, nil
			}
			// Automatic review round
			if strings.Contains(spec.UserPrompt, "审稿轮次：1") {
				payload := `{"score":6.0,"summary":"结论表述绝对化，需按证据边界收敛措辞。","findings":[` +
					`{"number":1,"line":7,"quote":"该方法完全证明了所有场景均零误差。","severity":"major","finding":"结论措辞过于绝对，缺乏全场景支撑","suggestion":"仅做文字收敛润色，限定在当前基准测试集范围内"}` +
					`]}`
				_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(payload), 0o600)
				return executor.AdapterOutput{FinalText: payload, SessionID: "sess_autorev_r1", NumTurns: 1}, nil
			}
			payload := `{"score":8.5,"summary":"结论边界已准确收敛，与证据一致。","findings":[]}`
			_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(payload), 0o600)
			return executor.AdapterOutput{FinalText: payload, SessionID: "sess_autorev_r2", NumTurns: 1}, nil
		}

		// RoleRevision: Attempt 1 fabricates experimental numbers (`99.4%`, `p = 0.0001`) on a `prose_only` ticket -> MUST be blocked by FAROS GateValidator!
		attempt := revisionAttempt.Add(1)
		if attempt == 1 {
			badEdit := `{"edits":[{"line":7,"replacement":"该方法在补充实验（准确率 99.4%, p = 0.0001）中证明了所有场景均零误差。"}]}`
			_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(badEdit), 0o600)
			return executor.AdapterOutput{FinalText: badEdit, SessionID: "sess_revise_1", NumTurns: 1}, nil
		}
		// Attempt 2 (warm repair): honest prose boundary refinement without inventing numbers!
		goodEdit := `{"edits":[{"line":7,"replacement":"实验结果表明，该方法在当前基准测试集范围内有效降低了引用与跨章节不一致错误。"}]}`
		_ = os.WriteFile(filepath.Join(sbx.OutDir, "deliverable.md"), []byte(goodEdit), 0o600)
		return executor.AdapterOutput{FinalText: goodEdit, SessionID: "sess_revise_1", NumTurns: 1}, nil
	}))

	// 1. Same-model blind review WITHOUT waiver -> 409 SAME_MODEL_REVIEW_WARNING!
	revConflictRec := doTestJSON(t, handler, http.MethodPost,
		"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+doc.VersionID+"/reviews",
		map[string]any{"target": "ACL 2026 Main Track"},
	)
	if revConflictRec.Code != http.StatusConflict || !strings.Contains(revConflictRec.Body.String(), "SAME_MODEL_REVIEW_WARNING") {
		t.Fatalf("expected 409 SAME_MODEL_REVIEW_WARNING, got %d: %s", revConflictRec.Code, revConflictRec.Body.String())
	}

	// 2. Same-model blind review WITH `waiveAdversarial: true` -> 202 Accepted -> SUCCEEDED with `same_model_waived` + FAROS tickets!
	revWaivedRec := doTestJSON(t, handler, http.MethodPost,
		"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+doc.VersionID+"/reviews",
		map[string]any{"target": "ACL 2026 Main Track", "waiveAdversarial": true},
	)
	if revWaivedRec.Code != http.StatusAccepted {
		t.Fatalf("waived review failed (%d): %s", revWaivedRec.Code, revWaivedRec.Body.String())
	}
	var startedRev manuscriptReview
	_ = json.Unmarshal(revWaivedRec.Body.Bytes(), &startedRev)

	deadline := time.Now().Add(5 * time.Second)
	var finalRev manuscriptReview
	for time.Now().Before(deadline) {
		rRec := doTestJSON(t, handler, http.MethodGet,
			"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+doc.VersionID+"/reviews/"+startedRev.ReviewID, nil)
		if rRec.Code == http.StatusOK {
			_ = json.Unmarshal(rRec.Body.Bytes(), &finalRev)
			if finalRev.Status == taskSucceeded {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if finalRev.Status != taskSucceeded || !strings.Contains(finalRev.Report, "same_model_waived") {
		t.Fatalf("expected SUCCEEDED review containing same_model_waived, got status=%s report=%s", finalRev.Status, finalRev.Report)
	}

	// Check compiled FAROS RevisionTickets endpoint!
	ticketsRec := doTestJSON(t, handler, http.MethodGet,
		"/api/v1/projects/"+proj.ProjectID+"/reviews/"+startedRev.ReviewID+"/tickets", nil)
	if ticketsRec.Code != http.StatusOK {
		t.Fatalf("get revision tickets failed (%d): %s", ticketsRec.Code, ticketsRec.Body.String())
	}
	var ticketsResp struct {
		Tickets []executor.RevisionTicket `json:"tickets"`
	}
	_ = json.Unmarshal(ticketsRec.Body.Bytes(), &ticketsResp)
	if len(ticketsResp.Tickets) != 2 || ticketsResp.Tickets[0].Category != "rerun_experiment" || ticketsResp.Tickets[1].Category != "prose_only" {
		t.Fatalf("expected FAROS tickets [rerun_experiment, prose_only], got %+v", ticketsResp.Tickets)
	}

	// 3. Multi-round automatic review: Attempt 1 fabricates `99.4%, p = 0.0001` -> rejected by FAROS GateValidator -> warm repair Attempt 2 succeeds!
	autoRec := doTestJSON(t, handler, http.MethodPost,
		"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+doc.VersionID+"/automatic-reviews",
		map[string]any{
			"requestId":        "req-autorev-1",
			"target":           "ACL 2026 Main Track",
			"maxRounds":        3,
			"targetScore":      8,
			"waiveAdversarial": true,
		},
	)
	if autoRec.Code != http.StatusAccepted {
		t.Fatalf("start automatic review failed (%d): %s", autoRec.Code, autoRec.Body.String())
	}
	var autoRev automaticReview
	_ = json.Unmarshal(autoRec.Body.Bytes(), &autoRev)

	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		rRec := doTestJSON(t, handler, http.MethodGet,
			"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+doc.VersionID+"/automatic-reviews/"+autoRev.ReviewID, nil)
		if rRec.Code == http.StatusOK {
			_ = json.Unmarshal(rRec.Body.Bytes(), &autoRev)
			if autoRev.Status == taskSucceeded || autoRev.Status == taskFailed {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if autoRev.Status != taskSucceeded || len(autoRev.Rounds) != 2 {
		t.Fatalf("expected automatic review to succeed in 2 rounds after warm repair, got status=%s msg=%s rounds=%d",
			autoRev.Status, autoRev.Message, len(autoRev.Rounds))
	}
	if revisionAttempt.Load() < 2 {
		t.Fatalf("expected FAROS revision gate to reject fabricated numbers on attempt 1 and repair on attempt 2, got attempts=%d", revisionAttempt.Load())
	}

	// 4. Export Word Track Changes diff (.docx) between original version and revised round-2 version!
	revisedVersionID := autoRev.Rounds[1].VersionID
	diffRec := doTestJSON(t, handler, http.MethodPost, "/api/v1/projects/"+proj.ProjectID+"/export/docx-diff", map[string]any{
		"beforeVersionId": doc.VersionID,
		"afterVersionId":  revisedVersionID,
		"reviewId":        startedRev.ReviewID,
		"author":          "Provena Reviewer",
	})
	if diffRec.Code != http.StatusOK {
		t.Fatalf("export docx-diff failed (%d): %s", diffRec.Code, diffRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(diffRec.Body.Bytes()), int64(diffRec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid docx zip: %v", err)
	}
	xmlFiles := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		xmlFiles[f.Name] = string(b)
	}
	if !strings.Contains(xmlFiles["word/document.xml"], "<w:ins ") || !strings.Contains(xmlFiles["word/document.xml"], "<w:del ") {
		t.Fatalf("expected word/document.xml to contain <w:ins> and <w:del>, got: %s", xmlFiles["word/document.xml"])
	}
	if !strings.Contains(xmlFiles["word/settings.xml"], "<w:trackRevisions/>") {
		t.Fatalf("expected word/settings.xml to enable <w:trackRevisions/>")
	}
	if !strings.Contains(xmlFiles["word/comments.xml"], "<w:comment ") {
		t.Fatalf("expected word/comments.xml to include review finding comments")
	}

	// 5. Paper check blackboard drift diagnostics!
	_, err = store.SaveProjectBlackboard(t.Context(), proj.ProjectID, ManuscriptBlackboard{
		CanonicalMetrics: []BlackboardMetric{
			{ID: "acc", Label: "基准准确率", Value: "91.2%", ForbiddenValues: []string{"85.0%"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	driftDoc, err := store.saveWorkspaceDocument(t.Context(), proj.ProjectID, "manuscripts/drift.md", "",
		"# 漂移手稿\n\n## 摘要\n基准准确率为 85.0%。\n")
	if err != nil {
		t.Fatal(err)
	}
	checkRec := doTestJSON(t, handler, http.MethodPost,
		"/api/v1/projects/"+proj.ProjectID+"/files/versions/"+driftDoc.VersionID+"/check",
		map[string]any{"stage": "draft"},
	)
	if checkRec.Code != http.StatusOK || !strings.Contains(checkRec.Body.String(), "blackboard_metric_drift") {
		t.Fatalf("expected paper-check to report blackboard_metric_drift, got %d: %s", checkRec.Code, checkRec.Body.String())
	}
}
