package workbench

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"research-agent/internal/inference"
)

func TestDynamicModelConfigStaleKickCannotResurrectClearedKey(t *testing.T) {
	for _, key := range []string{
		"RESEARCH_MODEL_BASE_URL",
		"RESEARCH_MODEL_API_KEY",
		"RESEARCH_MODEL_NAME",
		"RESEARCH_MODEL_REASONING_EFFORT",
	} {
		orig, had := os.LookupEnv(key)
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(key, orig)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}

	var oldKeyCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldKeyCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"# Stale\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(t.Context(), createProjectInput{
		RequestID:  "stale-kick-proj",
		Title:      "Stale kick protection",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	oldClient, err := inference.New(inference.Config{
		BaseURL: upstream.URL + "/v1",
		Model:   "old-model",
		APIKey:  "sk-revoked-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := NewDynamicHandler(store, nil, HandlerConfig{
		Model:          oldClient,
		ModelBaseURL:   upstream.URL + "/v1",
		ModelHasAPIKey: true,
	}, "sk-revoked-key", "")

	// Clear the model configuration completely (empty fields + keepApiKey=false).
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/model-connection/config",
		strings.NewReader(`{"baseUrl":"","apiKey":"","model":"","keepApiKey":false}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear model config = %d: %s", rec.Code, rec.Body.String())
	}

	// Queue an LLM task after model config has been cleared.
	now := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(t.Context(), `
		INSERT INTO tasks (project_id, task_id, instruction, revision, status, created_at, inputs_json)
		VALUES (?, 'queued-after-clear', 'Must not run with revoked key', 2, 'QUEUED', ?, '[]')
	`, project.ProjectID, now); err != nil {
		t.Fatal(err)
	}

	// Simulate a stale handler/turn/ResumeQueuedTasks calling back with the old pre-clear client.
	store.kickTaskQueue(project.ProjectID, oldClient)
	if err := store.ResumeQueuedTasks(t.Context(), oldClient); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)

	if got := oldKeyCalls.Load(); got != 0 {
		t.Fatalf("revoked model client was called %d times after config clear", got)
	}
	var status string
	if err := store.db.QueryRow(`SELECT status FROM tasks WHERE project_id = ? AND task_id = 'queued-after-clear'`, project.ProjectID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != taskQueued {
		t.Fatalf("queued task status = %s, want QUEUED", status)
	}
}

func TestScriptRunFinalizeTerminalPreservesCommittedCancelling(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "script-cancel-p1",
		Title:      "Script cancel atomicity",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}
	scriptDoc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "run.py", "", "print('hi')\n")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		runID  string
		status string
		phase  string
	}{
		{"failed", "sr-cancel-fail", scriptStatusFailed, scriptPhaseFailed},
		{"interrupted", "sr-cancel-int", scriptStatusInterrupted, scriptPhaseInterrupted},
		{"timed_out", "sr-cancel-to", scriptStatusTimedOut, scriptPhaseTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC().Format(createdAtLayout)
			if _, err := store.db.ExecContext(ctx, `
				INSERT INTO script_runs (
					run_id, project_id, request_id, script_path, script_version_id, script_sha256,
					status, phase, timeout_seconds, created_at
				) VALUES (?, ?, ?, ?, ?, ?, 'CANCELLING', ?, 30, ?)
			`, tc.runID, project.ProjectID, "req-"+tc.runID, scriptDoc.Path, scriptDoc.VersionID, scriptDoc.SHA256,
				scriptPhaseCancelling, now); err != nil {
				t.Fatal(err)
			}
			code := 1
			store.finalizeScriptRunTerminal(tc.runID, tc.status, tc.phase, &code, "out", "err", false, false, nil, "should be cleared")

			run, err := store.getScriptRun(ctx, project.ProjectID, tc.runID)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != scriptStatusCancelled || run.Phase != scriptPhaseCancelled {
				t.Fatalf("status/phase = %s/%s, want CANCELLED/cancelled", run.Status, run.Phase)
			}
			if run.ExitCode != nil {
				t.Fatalf("exitCode = %v, want nil", *run.ExitCode)
			}
			if run.ErrorMessage != "" {
				t.Fatalf("errorMessage = %q, want empty", run.ErrorMessage)
			}
		})
	}
}

func TestComputeWorkerCloseDoesNotHangWhenClosingMidSubmit(t *testing.T) {
	worker, err := OpenComputeWorker(t.TempDir(), "test-node", "secret-token-123456")
	if err != nil {
		t.Fatal(err)
	}
	handler := worker.Handler()

	csvBody := "baseline,variant\n1,2\n2,3\n"
	sum := sha256.Sum256([]byte(csvBody))
	digest := hex.EncodeToString(sum[:])

	pr, pw := io.Pipe()
	bodyStarted := make(chan struct{})
	submitDone := make(chan *httptest.ResponseRecorder, 1)

	go func() {
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1"+computeJobsPath+strings.Repeat("a", 32), pr)
		req.Header.Set("Authorization", "Bearer secret-token-123456")
		req.Header.Set("Content-Type", "text/csv")
		req.Header.Set("X-Input-SHA256", digest)
		rec := httptest.NewRecorder()
		close(bodyStarted)
		handler.ServeHTTP(rec, req)
		submitDone <- rec
	}()

	<-bodyStarted
	// Wait briefly until submit acquires slot and blocks reading body.
	deadline := time.Now().Add(2 * time.Second)
	for len(worker.slot) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- worker.Close()
	}()

	// Wait until Close() sets worker.closing = true, then finish sending body.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		worker.mu.Lock()
		closing := worker.closing
		worker.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, _ = pw.Write([]byte(csvBody))
	_ = pw.Close()

	select {
	case rec := <-submitDone:
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("submit during close = %d %s, want 503", rec.Code, rec.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for submit to exit during Close")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ComputeWorker.Close hung on mid-submit race")
	}
}

func TestProjectEventsSSEExitsOnBaseContextCancelAndDetachedClose(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(t.Context(), createProjectInput{
		RequestID:  "sse-shutdown-p1",
		Title:      "SSE Shutdown",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	baseCtx, cancelBase := context.WithCancel(context.Background())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:     NewHandler(store, nil, HandlerConfig{}),
		BaseContext: func(net.Listener) context.Context { return baseCtx },
	}
	go func() { _ = srv.Serve(ln) }()

	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+projectsPath+"/"+project.ProjectID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// Confirm SSE snapshot arrived so stream is actively parked in select loop.
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "event: snapshot") {
		t.Fatalf("expected SSE snapshot header, got %q err=%v", line, err)
	}

	start := time.Now()
	cancelBase()
	shutdownCtx, stopShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed with active SSE: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Shutdown stalled %v with BaseContext cancelled", elapsed)
	}

	// Also verify Store.Close cancels and waits for detached ops.
	opCtx, done, ok := store.beginDetachedOp()
	if !ok {
		t.Fatal("expected beginDetachedOp to succeed before Close")
	}
	opReleased := make(chan struct{})
	go func() {
		<-opCtx.Done()
		time.Sleep(20 * time.Millisecond)
		close(opReleased)
		done()
	}()
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	select {
	case <-opReleased:
	default:
		t.Fatal("store.Close returned before detached op finished")
	}
}

func TestProjectEventsSnapshotNoSkippedSeqUnderConcurrency(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "ev-snap-p1",
		Title:      "Event snapshot consistency",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}

	const totalWrites = 80
	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		for i := 0; i < totalWrites; i++ {
			_ = appendProjectEvent(ctx, store.db, project.ProjectID, projectEventFileSaved, fmt.Sprintf("f-%d", i), "saved", map[string]any{"i": i})
		}
	}()

	seen := make(map[int64]bool)
	var cursor int64
	deadline := time.Now().Add(10 * time.Second)
	for len(seen) < totalWrites && time.Now().Before(deadline) {
		snap, err := store.readProjectEventsSnapshot(ctx, project.ProjectID, cursor, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) == 0 && snap.LatestSeq > cursor {
			t.Fatalf("snapshot skipped unseen event: cursor=%d latestSeq=%d items=0", cursor, snap.LatestSeq)
		}
		for _, item := range snap.Items {
			seen[item.Seq] = true
			if item.Seq > cursor {
				cursor = item.Seq
			}
		}
		if snap.LatestSeq > cursor {
			cursor = snap.LatestSeq
		}
	}
	writeWG.Wait()
	// Drain any remaining events written right at the end.
	for {
		snap, err := store.readProjectEventsSnapshot(ctx, project.ProjectID, cursor, 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) == 0 {
			break
		}
		for _, item := range snap.Items {
			seen[item.Seq] = true
			if item.Seq > cursor {
				cursor = item.Seq
			}
		}
	}
	if len(seen) < totalWrites {
		t.Fatalf("missed events under concurrent polling: got %d, want at least %d", len(seen), totalWrites)
	}
}
