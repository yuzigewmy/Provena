package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
