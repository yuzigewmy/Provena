package workbench

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"research-agent/internal/inference"
	"research-agent/internal/runtimepkg"
)

// Exercise the HTTP workflow entry point, real queue, completion transaction and
// persisted project settings together. Each provider response reports 256 tokens.
func newPauseFixture(t *testing.T, mode, finishReason string) *proposalFixture {
	t.Helper()
	f := &proposalFixture{t: t, dataDir: t.TempDir()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"# Result\"},\"finish_reason\":%q}]}\n\ndata: {\"usage\":{\"completion_tokens\":256},\"choices\":[]}\n\ndata: [DONE]\n\n", finishReason)
	}))
	t.Cleanup(server.Close)
	model, err := inference.New(inference.Config{BaseURL: server.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	store, bridge, _, _ := newTestV12Workbench(t)
	f.store = store
	f.handler = NewHandler(store, nil, HandlerConfig{Model: model, ExecutorBridge: bridge})
	p, _, err := f.store.createProject(t.Context(), createProjectInput{RequestID: "project", Title: "Sampling", TemplateID: "experiment"})
	if err != nil {
		t.Fatal(err)
	}
	f.projectID = p.ProjectID
	f.projectPath = projectsPath + "/" + f.projectID
	f.base = f.projectPath + "/workflow"
	f.request(http.MethodPatch, f.projectPath+"/hitl-mode", fmt.Sprintf(`{"hitlMode":%q}`, mode), http.StatusOK)
	return f
}

func TestWorkflowProjectPauseModes(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		checkpoints bool
		waitAfter   []int32
	}{
		{hitlStepByStep, false, []int32{1, 2}},
		{hitlCoPilot, true, []int32{2}},
		{hitlGateAuto, true, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newPauseFixture(t, tc.mode, "stop")
			f.request(http.MethodPost, f.base, fmt.Sprintf(`{"requestId":"start","checkpoints":%t}`, tc.checkpoints), http.StatusCreated)
			for _, n := range tc.waitAfter {
				run := f.waitFor(workflowWaiting)
				if f.calls.Load() != n || run.Steps[n].Status != "PENDING" || run.ConfirmEachStep != (tc.mode == hitlStepByStep) {
					t.Fatalf("expected a checkpoint after step %d: calls=%d run=%+v", n, f.calls.Load(), run)
				}
				body := fmt.Sprintf(`{"requestId":"resume-%d","runId":%q,"expectedRevision":%d}`, n, run.RunID, run.Revision)
				f.request(http.MethodPost, f.base+"/continue", body, http.StatusAccepted)
				f.request(http.MethodPost, f.base+"/continue", body, http.StatusOK)
			}
			run := f.waitFor(workflowDone)
			var attempts int
			if err := f.store.db.QueryRow("SELECT COUNT(*) FROM tasks WHERE workflow_run_id = ?", run.RunID).Scan(&attempts); err != nil || attempts != 3 || f.calls.Load() != 3 {
				t.Fatalf("expected exactly one execution per step: attempts=%d calls=%d err=%v", attempts, f.calls.Load(), err)
			}
		})
	}
}

func TestWorkflowSmartPauseFromRunResults(t *testing.T) {
	for _, mode := range []string{hitlGateAuto, hitlCoPilot} {
		t.Run(mode, func(t *testing.T) { testSmartPauseFromRunResults(t, mode) })
	}
}

func testSmartPauseFromRunResults(t *testing.T, mode string) {
	for _, tc := range []struct{ name, reason string }{
		{"claim", "SMART_PAUSE_CLAIM_REFUTED"}, {"review", "SMART_PAUSE_REVIEW_STALLED"},
		{"model-calls", "SMART_PAUSE_BUDGET_CAP"}, {"output-tokens", "SMART_PAUSE_BUDGET_CAP"},
		{"below-per-round-cap", ""}, {"failed-repairs", "SMART_PAUSE_REPAIR_FAILED"}, {"truncated-output", "SMART_PAUSE_BUDGET_CAP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finishReason := "stop"
			if tc.name == "truncated-output" {
				finishReason = "length"
			}
			f := newPauseFixture(t, mode, finishReason)
			repairLimit := 2
			if mode == hitlCoPilot {
				repairLimit = 1
			}
			ctx := t.Context()
			switch tc.name {
			case "claim":
				if _, err := f.store.saveWorkspaceDocument(ctx, f.projectID, claimLedgerPath, "", "| C1 | Core claim | Experiment | A | B | C | refuted |"); err != nil {
					t.Fatal(err)
				}
			case "review":
				doc, err := f.store.saveWorkspaceDocument(ctx, f.projectID, "review-source.md", "", "# Draft")
				if err != nil {
					t.Fatal(err)
				}
				review, _, err := f.store.startAutomaticReview(ctx, f.projectID, doc.VersionID, "review", automaticReviewOptions{Target: "Quality", MaxRounds: 4, TargetScore: 9}, modelSnapshot{Model: "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.store.db.ExecContext(ctx, "UPDATE automatic_reviews SET rounds_json = ? WHERE task_id = ?", `[{"score":7},{"score":7},{"score":6}]`, review.ReviewID); err != nil {
					t.Fatal(err)
				}
				if _, err := f.store.db.ExecContext(ctx, "UPDATE tasks SET status = 'SUCCEEDED' WHERE task_id = ?", review.ReviewID); err != nil {
					t.Fatal(err)
				}
			case "model-calls", "output-tokens", "below-per-round-cap", "truncated-output":
				maxRuns, maxTokens := 0, 0
				switch tc.name {
				case "model-calls":
					maxRuns = 1
				case "output-tokens", "truncated-output":
					maxTokens = 256
				case "below-per-round-cap":
					maxTokens = 400
				}
				f.request(http.MethodPatch, f.projectPath, fmt.Sprintf(`{"requestId":"limits","expectedRevision":1,"maxModelRuns":%d,"maxOutputTokens":%d}`, maxRuns, maxTokens), http.StatusOK)
			case "failed-repairs":
				bin, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv(runtimepkg.EnvClaudeBin, bin)
				f.store.ExecutorBridge().Coordinator.MaxWarmRepairs = repairLimit
				f.request(http.MethodPost, "/api/v1/ccswitch/profiles", `{"action":"upsert","profile":{"id":"pause-cli","appType":"claude","name":"Fixture","baseUrl":"http://127.0.0.1:18080","apiKey":"test-only","model":"fixture"}}`, http.StatusOK)
				f.store.ExecutorBridge().Coordinator.ClaudeBinary = func() (string, []string, bool) {
					return bin, []string{"-test.run=^TestPauseCLIHelper$", "--", "pause-fixture"}, true
				}
			}
			f.request(http.MethodPost, f.base, `{"requestId":"start","checkpoints":false}`, http.StatusCreated)
			if tc.reason == "" {
				f.waitFor(workflowDone)
				return
			}
			run := f.waitFor(workflowPaused)
			assertPauseReason(t, f, run, tc.reason)
			step := taskSucceeded
			if tc.name == "failed-repairs" || tc.name == "truncated-output" {
				step = taskFailed
			}
			if run.Steps[0].Status != step || run.Steps[1].Status != "PENDING" {
				t.Fatalf("unexpected steps at pause: %+v", run.Steps)
			}
			if tc.name == "failed-repairs" {
				var repairs int
				if err := f.store.db.QueryRowContext(ctx, `SELECT repair_attempts FROM executor_runs WHERE project_id = ? AND gate_status = 'failed'`, f.projectID).Scan(&repairs); err != nil || repairs != repairLimit {
					t.Fatalf("expected %d failed repairs: %d, %v", repairLimit, repairs, err)
				}
			}
			var index int
			if err := f.store.db.QueryRowContext(ctx, "SELECT step_no FROM workflow_runs WHERE run_id = ?", run.RunID).Scan(&index); err != nil || (index == 0) != (step == taskFailed) {
				t.Fatalf("unexpected resume step %d, err=%v", index, err)
			}
		})
	}
}

func TestWorkflowSmartPauseAtExistingCheckpoint(t *testing.T) {
	for _, tc := range []struct{ name, through, status string }{
		{"hard", "", workflowWaiting}, {"range", "plan", workflowRangeCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPauseFixture(t, hitlCoPilot, "stop")
			f.request(http.MethodPatch, f.projectPath, `{"requestId":"limits","expectedRevision":1,"maxModelRuns":2}`, http.StatusOK)
			f.request(http.MethodPost, f.base, fmt.Sprintf(`{"requestId":"start","checkpoints":true,"throughStep":%q}`, tc.through), http.StatusCreated)
			run := f.waitFor(tc.status)
			assertPauseReason(t, f, run, "SMART_PAUSE_BUDGET_CAP")
			f.request(http.MethodPatch, f.projectPath, `{"requestId":"raise","expectedRevision":2,"maxModelRuns":3}`, http.StatusOK)
			f.resume(run, "resume", "")
			f.waitFor(workflowDone)
		})
	}
}

func assertPauseReason(t *testing.T, f *proposalFixture, run WorkflowRun, want string) {
	t.Helper()
	var reason string
	if err := f.store.db.QueryRowContext(t.Context(), `SELECT json_extract(payload_json, '$.reason') FROM project_events
		WHERE project_id = ? AND entity_id = ? AND kind = ? ORDER BY seq DESC LIMIT 1`, f.projectID, run.RunID, projectEventWorkflowCheckpoint).Scan(&reason); err != nil || reason != want {
		t.Fatalf("expected %s, got %q, err=%v", want, reason, err)
	}
}

// The coordinator invokes the test binary as a CLI, on Windows and Unix alike.
func TestPauseCLIHelper(t *testing.T) {
	if !slices.Contains(os.Args, "pause-fixture") {
		return
	}
	if err := os.WriteFile("out/deliverable.md", []byte("# Result"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("out/blackboard-patch.json", []byte("[true]"), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Println(`{"type":"result","session_id":"pause-session","num_turns":1,"result":"done"}`)
}
