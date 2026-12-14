package workbench

import (
	"encoding/json"
	"fmt"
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
	"research-agent/internal/inference"
)

func newFixtureWorkflowModel(t *testing.T, handler func(call int32, prompt string) string) (*inference.Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var joined strings.Builder
		for _, m := range req.Messages {
			joined.WriteString(m.Content)
			joined.WriteByte('\n')
		}
		n := calls.Add(1)
		reply := handler(n, joined.String())
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply)
	}))
	t.Cleanup(srv.Close)
	client, err := inference.New(inference.Config{BaseURL: srv.URL, Model: "fixture-hitl"})
	if err != nil {
		t.Fatal(err)
	}
	return client, &calls
}

func TestWorkflowHITLAdvancement(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	model, calls := newFixtureWorkflowModel(t, func(call int32, prompt string) string {
		if strings.Contains(prompt, "recommendedNumber") {
			return `{"candidates":[
				{"number":1,"noveltyScore":8,"strength":"Reliable baseline","risk":"Variable shade","effort":"Low","evidenceKeys":[]},
				{"number":2,"noveltyScore":7,"strength":"Paired observations","risk":"Limited field access","effort":"Moderate","evidenceKeys":[]},
				{"number":3,"noveltyScore":6,"strength":"Repeatable measures","risk":"Seasonal imbalance","effort":"Moderate","evidenceKeys":[]}
			],"recommendedNumber":1,"recommendationReason":"Baseline data already collected."}`
		}
		if strings.Contains(prompt, "\"ideas\"") || strings.Contains(prompt, "8 至 12") || strings.Contains(prompt, "8 to 12") {
			return `{"ideas":[
				{"title":"Idea 1","summary":"Summary 1."},
				{"title":"Idea 2","summary":"Summary 2."},
				{"title":"Idea 3","summary":"Summary 3."},
				{"title":"Idea 4","summary":"Summary 4."},
				{"title":"Idea 5","summary":"Summary 5."},
				{"title":"Idea 6","summary":"Summary 6."},
				{"title":"Idea 7","summary":"Summary 7."},
				{"title":"Idea 8","summary":"Summary 8."}
			]}`
		}
		return fmt.Sprintf("# 步骤产物 %d\n\n已完成阶段分析。", call)
	})

	openWorkbench := func() (*Store, http.Handler) {
		t.Helper()
		st, err := Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		// Ensure ExecutorBridge is present so /hitl-mode endpoint is registered, while model drives step output.
		br, err := NewExecutorBridge(st, dataDir, filepath.Join(t.TempDir(), ".agents"), "http://127.0.0.1:18089")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = br.Close() })
		st.SetExecutorBridge(br)
		h := NewHandler(st, nil, HandlerConfig{Model: model, ExecutorBridge: br})
		return st, h
	}

	store, handler := openWorkbench()
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()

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

	waitRunStatus := func(projectID string, targets ...string) WorkflowRun {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			res := callHTTP(http.MethodGet, projectsPath+"/"+projectID+"/workflow", "", http.StatusOK)
			var snap struct {
				Run *WorkflowRun `json:"run"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Run != nil {
				for _, want := range targets {
					if snap.Run.Status == want {
						return *snap.Run
					}
				}
				if snap.Run.Status == "FAILED" {
					t.Fatalf("workflow unexpectedly FAILED: %+v", snap.Run)
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %v, last=%+v", targets, snap.Run)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// 1. step-by-step mode on normal non-checkpoint step (experiment step 0 "scope", checkpoints=false).
	projStep, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "hitl-step-proj",
		Title:      "逐步模式工作流验收",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+projStep.ProjectID+"/hitl-mode", `{"hitlMode":"step-by-step"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+projStep.ProjectID+"/workflow", `{"requestId":"start-step-1","checkpoints":false}`, http.StatusCreated)

	waitingRun := waitRunStatus(projStep.ProjectID, workflowWaiting)
	if waitingRun.Steps[0].Status != taskSucceeded || waitingRun.Steps[1].Status != "PENDING" {
		t.Fatalf("expected step 0 SUCCEEDED and step 1 PENDING, got %+v", waitingRun.Steps)
	}
	var queuedCount int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workflow_run_id = ? AND status IN ('QUEUED', 'RUNNING')`, waitingRun.RunID).Scan(&queuedCount); err != nil {
		t.Fatal(err)
	}
	if queuedCount != 0 {
		t.Fatalf("expected 0 queued successor tasks while WAITING_CHECKPOINT, got %d", queuedCount)
	}

	// Verify checkpoint event carries reason and nextStepKey.
	var evSnap ProjectEventsSnapshot
	if err := json.Unmarshal(callHTTP(http.MethodGet, projectsPath+"/"+projStep.ProjectID+"/events?after=0&limit=50", "", http.StatusOK).Body.Bytes(), &evSnap); err != nil {
		t.Fatal(err)
	}
	foundStepPauseEvent := false
	for _, ev := range evSnap.Items {
		if ev.Kind == projectEventWorkflowCheckpoint && ev.EntityID == waitingRun.RunID {
			var payload map[string]any
			if err := json.Unmarshal(ev.Payload, &payload); err == nil {
				if payload["reason"] == "STEP_BY_STEP_REVIEW" && payload["nextStepKey"] == waitingRun.Steps[1].Key {
					foundStepPauseEvent = true
				}
			}
		}
	}
	if !foundStepPauseEvent {
		t.Fatalf("expected workflow.checkpoint event with STEP_BY_STEP_REVIEW and nextStepKey=%s, got %+v", waitingRun.Steps[1].Key, evSnap.Items)
	}

	// Restart server, verify WAITING_CHECKPOINT survives, continue once, replay same requestId, reject stale revision.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, handler = openWorkbench()
	afterRestart := waitRunStatus(projStep.ProjectID, workflowWaiting)
	if afterRestart.RunID != waitingRun.RunID {
		t.Fatalf("run changed across restart: %+v vs %+v", afterRestart, waitingRun)
	}

	// Pause HITL before continuing? Still step-by-step, so step 1 ("plan") will run and pause before step 2 (or complete if 2 steps).
	// First switch project to gate-auto before continuing so we verify runtime reads current DB value in finishWorkflowStep,
	// wait: let's keep step-by-step for continue idempotency check first!
	contBody := fmt.Sprintf(`{"requestId":"cont-step-1","runId":%q,"expectedRevision":%d}`, afterRestart.RunID, afterRestart.Revision)
	callHTTP(http.MethodPost, projectsPath+"/"+projStep.ProjectID+"/workflow/continue", contBody, http.StatusAccepted)
	// Replay identical requestId -> HTTP 200 idempotent, must NOT enqueue a duplicate task.
	callHTTP(http.MethodPost, projectsPath+"/"+projStep.ProjectID+"/workflow/continue", contBody, http.StatusOK)
	// Different requestId with stale revision -> HTTP 409 conflict.
	staleBody := fmt.Sprintf(`{"requestId":"cont-stale","runId":%q,"expectedRevision":%d}`, afterRestart.RunID, afterRestart.Revision)
	callHTTP(http.MethodPost, projectsPath+"/"+projStep.ProjectID+"/workflow/continue", staleBody, http.StatusConflict)

	var step1TaskCount int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workflow_run_id = ? AND workflow_step = 1`, afterRestart.RunID).Scan(&step1TaskCount); err != nil {
		t.Fatal(err)
	}
	if step1TaskCount != 1 {
		t.Fatalf("expected exactly 1 task created for step 1 after continue + replay, got %d", step1TaskCount)
	}

	// Experiment has 3 steps (scope -> plan -> check); step 1 pauses before step 2, then final step completes without extra tail pause.
	waitingStep2 := waitRunStatus(projStep.ProjectID, workflowWaiting)
	callHTTP(http.MethodPost, projectsPath+"/"+projStep.ProjectID+"/workflow/continue",
		fmt.Sprintf(`{"requestId":"cont-step-2","runId":%q,"expectedRevision":%d}`, waitingStep2.RunID, waitingStep2.Revision),
		http.StatusAccepted)
	doneStep := waitRunStatus(projStep.ProjectID, workflowDone)
	if doneStep.Status != workflowDone {
		t.Fatalf("expected final step in step-by-step to finish COMPLETED without tail checkpoint, got %+v", doneStep)
	}

	// 2. gate-auto mode on identical case advances automatically from start to COMPLETED.
	beforeGateCalls := calls.Load()
	projGate, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "hitl-gate-proj",
		Title:      "自动门禁推进验收",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+projGate.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+projGate.ProjectID+"/workflow", `{"requestId":"start-gate-1","checkpoints":false}`, http.StatusCreated)
	doneGate := waitRunStatus(projGate.ProjectID, workflowDone)
	if doneGate.Status != workflowDone || calls.Load() <= beforeGateCalls {
		t.Fatalf("expected gate-auto to run straight to COMPLETED, got %+v", doneGate)
	}

	// 3. co-pilot mode honors template checkpoints (experiment plan step has checkpoint=true when checkpoints=true).
	projCopilot, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "hitl-copilot-proj",
		Title:      "协同检查点验收",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPost, projectsPath+"/"+projCopilot.ProjectID+"/workflow", `{"requestId":"start-cp-1","checkpoints":true}`, http.StatusCreated)
	cpWait := waitRunStatus(projCopilot.ProjectID, workflowWaiting)
	// In experiment workflow, step 0 (scope) has checkpoint=false, step 1 (plan) has checkpoint=true -> pauses after step 1!
	if cpWait.Steps[0].Status != taskSucceeded || cpWait.Steps[1].Status != taskSucceeded || cpWait.Steps[2].Status != "PENDING" {
		t.Fatalf("expected co-pilot to auto-pass step 0 and pause at template checkpoint after step 1, got %+v", cpWait.Steps)
	}

	// 4. step-by-step on topic workflow with checkpoints=false + throughStep="shortlist":
	// Step 0 (sources) pauses -> continue -> Step 1 (brainstorm) pauses -> continue -> Step 2 (shortlist) MUST enter WAITING_TOPIC_CHOICE (never auto-pick!) -> select-topic enters RANGE_COMPLETED without queuing step 3 (contract)!
	projTopic, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "hitl-topic-proj",
		Title:      "选题逐步确认与区间终点",
		TemplateID: "topic",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+projTopic.ProjectID+"/hitl-mode", `{"hitlMode":"step-by-step"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+projTopic.ProjectID+"/workflow", `{"requestId":"start-topic-1","checkpoints":false,"throughStep":"shortlist"}`, http.StatusCreated)
	topicWait0 := waitRunStatus(projTopic.ProjectID, workflowWaiting)
	callHTTP(http.MethodPost, projectsPath+"/"+projTopic.ProjectID+"/workflow/continue",
		fmt.Sprintf(`{"requestId":"cont-topic-1","runId":%q,"expectedRevision":%d}`, topicWait0.RunID, topicWait0.Revision),
		http.StatusAccepted)
	topicWait1 := waitRunStatus(projTopic.ProjectID, workflowWaiting)
	callHTTP(http.MethodPost, projectsPath+"/"+projTopic.ProjectID+"/workflow/continue",
		fmt.Sprintf(`{"requestId":"cont-topic-2","runId":%q,"expectedRevision":%d}`, topicWait1.RunID, topicWait1.Revision),
		http.StatusAccepted)
	topicChoiceWait := waitRunStatus(projTopic.ProjectID, workflowWaitingTopic)
	if topicChoiceWait.TopicChoice == nil || topicChoiceWait.TopicChoice.SelectedNumber != 0 {
		t.Fatalf("expected WAITING_TOPIC_CHOICE without auto-selected topic, got %+v", topicChoiceWait.TopicChoice)
	}
	callHTTP(http.MethodPost, projectsPath+"/"+projTopic.ProjectID+"/workflow/select-topic",
		fmt.Sprintf(`{"requestId":"pick-topic-1","runId":%q,"expectedRevision":%d,"candidateNumber":2}`, topicChoiceWait.RunID, topicChoiceWait.Revision),
		http.StatusOK)
	topicRangeDone := waitRunStatus(projTopic.ProjectID, workflowRangeCompleted)
	if topicRangeDone.Steps[3].Status != "PENDING" {
		t.Fatalf("expected step 3 (contract) to stay PENDING at range boundary, got %+v", topicRangeDone.Steps)
	}
}

func TestWorkflowSmartPauseIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub CLI script")
	}
	ctx := t.Context()
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("PROVENA_ALLOW_HOST_CLI_FALLBACK", "0")
	t.Setenv("PROVENA_CODEX_BIN", "")

	stubDir := t.TempDir()
	fakeClaude := filepath.Join(stubDir, "claude")
	modeFile := filepath.Join(stubDir, "mode.txt")
	tokensFile := filepath.Join(stubDir, "tokens.txt")
	if err := os.WriteFile(modeFile, []byte("exhaust_repairs"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokensFile, []byte("120"), 0o644); err != nil {
		t.Fatal(err)
	}
	cliScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "claude-code 1.2.3"
  exit 0
fi
MODE=$(cat %q)
OUT_TOK=$(cat %q)
if [ "$MODE" = "network_fail" ]; then
  echo "upstream network failure" >&2
  exit 1
fi
mkdir -p out
if [ "$MODE" = "exhaust_repairs" ]; then
  printf '# 综述结果\n\n未登记引用 [@ref-unverified-bad]。\n' > out/deliverable.md
  echo '{"type":"system","subtype":"init","session_id":"ses_exhaust","model":"claude-sonnet-4-6"}'
  echo '{"type":"result","session_id":"ses_exhaust","num_turns":1,"duration_ms":10,"result":"done","usage":{"input_tokens":100,"cache_read_input_tokens":0,"output_tokens":'"$OUT_TOK"'}}'
  exit 0
fi
if [ "$MODE" = "no_session" ]; then
  printf '# 综述结果\n\n未登记引用 [@ref-unverified-bad]。\n' > out/deliverable.md
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"done","usage":{"input_tokens":100,"cache_read_input_tokens":0,"output_tokens":40}}'
  exit 0
fi
printf '# 阶段成果\n\n本阶段分析已完成。\n' > out/deliverable.md
echo '{"type":"system","subtype":"init","session_id":"ses_ok","model":"claude-sonnet-4-6"}'
echo '{"type":"result","session_id":"ses_ok","num_turns":1,"duration_ms":10,"result":"done","usage":{"input_tokens":900,"cache_read_input_tokens":0,"output_tokens":'"$OUT_TOK"'}}'
`, modeFile, tokensFile)
	if err := os.WriteFile(fakeClaude, []byte(cliScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVENA_CLAUDE_BIN", fakeClaude)

	dataDir := t.TempDir()
	agentsDir := filepath.Join(t.TempDir(), ".agents")
	_ = os.MkdirAll(filepath.Join(agentsDir, "rules"), 0o755)
	_ = os.WriteFile(filepath.Join(agentsDir, "rules", "AGENTS.md"), []byte("# Rules\n"), 0o644)

	openWB := func() (*Store, *ExecutorBridge, http.Handler) {
		t.Helper()
		st, err := Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		br, err := NewExecutorBridge(st, dataDir, agentsDir, "http://127.0.0.1:18090")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		st.SetExecutorBridge(br)
		if _, err := br.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
			ID:       "claude-smartpause",
			AppType:  ccswitch.AppClaude,
			Name:     "Claude SmartPause",
			BaseURL:  "http://127.0.0.1:19991",
			APIKey:   "test-token-smartpause-1122",
			Model:    "claude-sonnet-4-6",
			AuthMode: ccswitch.AuthModeAPIKey,
		}); err != nil {
			_ = br.Close()
			_ = st.Close()
			t.Fatal(err)
		}
		h := NewHandler(st, nil, HandlerConfig{ExecutorBridge: br})
		br.SetLoopbackOrigin("http://127.0.0.1:18090")
		return st, br, h
	}

	store, bridge, handler := openWB()
	defer func() {
		if bridge != nil {
			_ = bridge.Close()
		}
		if store != nil {
			_ = store.Close()
		}
	}()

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

	waitRun := func(projectID string, targets ...string) WorkflowRun {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			res := callHTTP(http.MethodGet, projectsPath+"/"+projectID+"/workflow", "", http.StatusOK)
			var snap struct {
				Run *WorkflowRun `json:"run"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Run != nil {
				for _, want := range targets {
					if snap.Run.Status == want {
						return *snap.Run
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %v, last=%+v", targets, snap.Run)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// 1. Exhausted gate repairs -> PAUSED at current step with SMART_PAUSE_REPAIR_FAILED and zero formal artifact.
	projRepair, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "sp-repair-proj",
		Title:      "门禁修复耗尽停点",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+projRepair.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	// Start paper workflow (step 0: outline -> usesLiterature -> checkWorkflowCitations rejects @ref-unverified-bad).
	callHTTP(http.MethodPost, projectsPath+"/"+projRepair.ProjectID+"/workflow", `{"requestId":"sp-repair-start","checkpoints":false}`, http.StatusCreated)
	pausedRepair := waitRun(projRepair.ProjectID, workflowPaused)
	if pausedRepair.PauseReason != "SMART_PAUSE_REPAIR_FAILED" {
		t.Fatalf("expected SMART_PAUSE_REPAIR_FAILED, got reason=%q run=%+v", pausedRepair.PauseReason, pausedRepair)
	}
	if pausedRepair.Steps[0].ArtifactID != "" || pausedRepair.Steps[0].Status != taskFailed {
		t.Fatalf("expected step 0 FAILED with no formal artifact, got %+v", pausedRepair.Steps[0])
	}
	if pausedRepair.Steps[1].Status != "PENDING" {
		t.Fatalf("expected step 1 not started, got %+v", pausedRepair.Steps[1])
	}

	// Missing session or network failure -> ordinary FAILED, NOT SMART_PAUSE_REPAIR_FAILED.
	for _, subMode := range []string{"no_session", "network_fail"} {
		_ = os.WriteFile(modeFile, []byte(subMode), 0o644)
		pSub, _, err := store.createProject(ctx, createProjectInput{
			RequestID:  "sp-" + subMode,
			Title:      "普通失败对照 " + subMode,
			TemplateID: "paper",
		})
		if err != nil {
			t.Fatal(err)
		}
		callHTTP(http.MethodPatch, projectsPath+"/"+pSub.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
		callHTTP(http.MethodPost, projectsPath+"/"+pSub.ProjectID+"/workflow", `{"requestId":"start-`+subMode+`","checkpoints":false}`, http.StatusCreated)
		failedRun := waitRun(pSub.ProjectID, taskFailed)
		if failedRun.PauseReason == "SMART_PAUSE_REPAIR_FAILED" {
			t.Fatalf("mode %s must stay ordinary FAILED, not SMART_PAUSE_REPAIR_FAILED: %+v", subMode, failedRun)
		}
	}

	// 2. Claim Ledger refuted -> step 0 succeeds & retains artifact, pauses BEFORE step 1 with SMART_PAUSE_CLAIM_REFUTED
	// (even in step-by-step mode, concrete risk takes precedence over generic STEP_BY_STEP_REVIEW).
	_ = os.WriteFile(modeFile, []byte("ok"), 0o644)
	_ = os.WriteFile(tokensFile, []byte("120"), 0o644)
	projRefuted, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "sp-refuted-proj",
		Title:      "主张证伪优先熔断",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	ledgerMD := strings.Join([]string{
		"# Claim Ledger",
		"",
		"| Claim ID | Claim | Evidence | Uncertainty | Counterexample | Target Figure | Status |",
		"|---|---|---|---|---|---|---|",
		"| C1 | 核心假设成立 | exp-run-1 | 95% CI | 对照组反例 | Fig.1 | refuted |",
	}, "\n") + "\n"
	if _, err := store.saveWorkspaceDocument(ctx, projRefuted.ProjectID, claimLedgerPath, "", ledgerMD); err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+projRefuted.ProjectID+"/hitl-mode", `{"hitlMode":"step-by-step"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+projRefuted.ProjectID+"/workflow", `{"requestId":"start-refuted","checkpoints":false}`, http.StatusCreated)
	pausedRefuted := waitRun(projRefuted.ProjectID, workflowPaused)
	if pausedRefuted.PauseReason != "SMART_PAUSE_CLAIM_REFUTED" {
		t.Fatalf("expected SMART_PAUSE_CLAIM_REFUTED to take priority over step-by-step, got %q (%+v)", pausedRefuted.PauseReason, pausedRefuted)
	}
	if pausedRefuted.Steps[0].Status != taskSucceeded || pausedRefuted.Steps[0].ArtifactID == "" || pausedRefuted.Steps[1].Status != "PENDING" {
		t.Fatalf("expected step 0 artifact preserved and step 1 pending, got %+v", pausedRefuted.Steps)
	}
	if !strings.Contains(pausedRefuted.PauseMessage, claimLedgerPath) {
		t.Fatalf("expected pause message to point to %s, got %q", claimLedgerPath, pausedRefuted.PauseMessage)
	}

	// 3. Single-call Usage.OutputTokens boundary 767 / 768 / 769 against max_output_tokens = 768.
	runOutputCapCase := func(name string, outTokens int, wantPaused bool) {
		t.Helper()
		_ = os.WriteFile(tokensFile, []byte(fmt.Sprintf("%d", outTokens)), 0o644)
		p, _, err := store.createProject(ctx, createProjectInput{
			RequestID:  "sp-tok-" + name,
			Title:      "单次输出上限 " + name,
			TemplateID: "experiment",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE projects SET max_output_tokens = 768 WHERE project_id = ?`, p.ProjectID); err != nil {
			t.Fatal(err)
		}
		callHTTP(http.MethodPatch, projectsPath+"/"+p.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
		callHTTP(http.MethodPost, projectsPath+"/"+p.ProjectID+"/workflow", `{"requestId":"start-tok-`+name+`","checkpoints":false}`, http.StatusCreated)
		if !wantPaused {
			done := waitRun(p.ProjectID, workflowDone)
			if done.Status != workflowDone {
				t.Fatalf("tokens=%d should NOT pause at 768 cap, got %+v", outTokens, done)
			}
			return
		}
		paused := waitRun(p.ProjectID, workflowPaused)
		if paused.PauseReason != "SMART_PAUSE_BUDGET_CAP" {
			t.Fatalf("tokens=%d expected SMART_PAUSE_BUDGET_CAP, got %q (%+v)", outTokens, paused.PauseReason, paused)
		}
		if paused.Steps[0].Status != taskSucceeded || paused.Steps[1].Status != "PENDING" {
			t.Fatalf("tokens=%d expected step 0 succeeded and paused before step 1, got %+v", outTokens, paused.Steps)
		}
		if outTokens == 768 {
			// Verify restart durability + raising budget resumes exactly once.
			_ = bridge.Close()
			_ = store.Close()
			store, bridge, handler = openWB()
			after := waitRun(p.ProjectID, workflowPaused)
			if after.PauseReason != "SMART_PAUSE_BUDGET_CAP" {
				t.Fatalf("pause reason lost after restart: %+v", after)
			}
			if _, err := store.db.ExecContext(ctx, `UPDATE projects SET max_output_tokens = 2048 WHERE project_id = ?`, p.ProjectID); err != nil {
				t.Fatal(err)
			}
			contReq := fmt.Sprintf(`{"requestId":"resume-tok-768","runId":%q,"expectedRevision":%d}`, after.RunID, after.Revision)
			callHTTP(http.MethodPost, projectsPath+"/"+p.ProjectID+"/workflow/continue", contReq, http.StatusAccepted)
			callHTTP(http.MethodPost, projectsPath+"/"+p.ProjectID+"/workflow/continue", contReq, http.StatusOK)
			done := waitRun(p.ProjectID, workflowDone)
			if done.Status != workflowDone {
				t.Fatalf("expected workflow to finish after raising max_output_tokens, got %+v", done)
			}
		}
	}
	runOutputCapCase("767", 767, false)
	runOutputCapCase("768", 768, true)
	runOutputCapCase("769", 769, true)
	runOutputCapCase("unreported-zero", 0, false)

	// 4. Single remaining dispatch slot (max_model_runs=1) with two competing tasks + local step consuming 0 dispatches.
	projRace, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "sp-dispatch-race",
		Title:      "单次派发名额竞争与本地步骤零消耗",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE projects SET max_model_runs = 1 WHERE project_id = ?`, projRace.ProjectID); err != nil {
		t.Fatal(err)
	}
	localDoc, err := store.saveWorkspaceDocument(ctx, projRace.ProjectID, "paper/local.md", "", "# 摘要\n\n本地检查不消耗模型调用。\n")
	if err != nil {
		t.Fatal(err)
	}
	localTask, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       projRace.ProjectID,
		RequestID:       "local-check-prop",
		Action:          proposeTask,
		Kind:            manuscriptCheckTask,
		Instruction:     "结构核对",
		InputVersionIDs: []string{localDoc.VersionID},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        projRace.ProjectID,
		TaskID:           localTask.TaskID,
		RequestID:        "local-check-conf",
		Action:           confirmTask,
		ExpectedRevision: localTask.Revision,
	}, true); err != nil {
		t.Fatal(err)
	}
	store.kickTaskQueue(projRace.ProjectID, nil)
	dlLocal := time.Now().Add(4 * time.Second)
	for {
		var st string
		_ = store.db.QueryRowContext(ctx, `SELECT status FROM tasks WHERE task_id = ?`, localTask.TaskID).Scan(&st)
		if st == taskSucceeded {
			break
		}
		if time.Now().After(dlLocal) {
			t.Fatalf("local manuscript-check task timed out, status=%s", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	usedAfterLocal, err := projectModelRunsUsed(ctx, store.db, projRace.ProjectID)
	if err != nil || usedAfterLocal != 0 {
		t.Fatalf("expected local step to consume 0 model dispatches, got %d (%v)", usedAfterLocal, err)
	}

	// Now create an active RUNNING task and an active RUNNING turn and race recordModelDispatch against max_model_runs = 1.
	nowStr := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO tasks(project_id, task_id, instruction, status, created_at) VALUES (?, 'race-task-a', 'race', 'RUNNING', ?)`,
		projRace.ProjectID, nowStr); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO turns(project_id, turn_id, request_id, user_text, status, created_at) VALUES (?, 'race-turn-b', 'race-req-b', 'race', 'RUNNING', ?)`,
		projRace.ProjectID, nowStr); err != nil {
		t.Fatal(err)
	}
	var wins, budgetErrs atomic.Int32
	doneCh := make(chan struct{}, 2)
	go func() {
		dErr := store.recordModelDispatch(ctx, projRace.ProjectID, "race-task-a", "")
		if dErr == nil {
			wins.Add(1)
		} else if dErr == errModelRunBudgetExceeded {
			budgetErrs.Add(1)
		}
		doneCh <- struct{}{}
	}()
	go func() {
		dErr := store.recordModelDispatch(ctx, projRace.ProjectID, "", "race-turn-b")
		if dErr == nil {
			wins.Add(1)
		} else if dErr == errModelRunBudgetExceeded {
			budgetErrs.Add(1)
		}
		doneCh <- struct{}{}
	}()
	<-doneCh
	<-doneCh
	usedFinal, _ := projectModelRunsUsed(ctx, store.db, projRace.ProjectID)
	if wins.Load() != 1 || budgetErrs.Load() != 1 || usedFinal != 1 {
		t.Fatalf("expected exact 1 dispatch win and 1 budget block, got wins=%d blocked=%d used=%d", wins.Load(), budgetErrs.Load(), usedFinal)
	}
}
