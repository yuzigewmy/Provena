package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDynamicModelConfigAndDiscoverSecurity(t *testing.T) {
	// Preserve and restore process env modified by dynamic config updates.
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

	const secretKey = "sk-test'quoted$key"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/models":
			// Simulate SPA HTML fallback on root path without /v1.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><html></html>")
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"alpha-ok"},{"id":"beta-bad"},{"id":"gamma-ok"}]}`)
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if body.Model == "beta-bad" {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"正常\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	otherHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("leaked Authorization header to another origin: %q", r.Header.Get("Authorization"))
		}
		http.Error(w, "should not be reached", http.StatusTeapot)
	}))
	defer otherHost.Close()

	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	runScript := filepath.Join(t.TempDir(), "run.sh")
	initialScript := "#!/usr/bin/env zsh\nexec ./research-agent\n"
	if err := os.WriteFile(runScript, []byte(initialScript), 0o755); err != nil {
		t.Fatal(err)
	}

	handler := NewDynamicHandler(store, nil, HandlerConfig{}, "", runScript)

	doReq := func(method, path, body string, wantStatus int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, wantStatus, rec.Body.String())
		}
		out := rec.Body.String()
		if strings.Contains(out, secretKey) {
			t.Fatalf("%s %s leaked secret API key in response", method, path)
		}
		return out
	}

	// 1. Save config with single quotes & $ in API key; verify shell escaping and persisted=true.
	savePayload := fmt.Sprintf(`{"baseUrl":%q,"apiKey":%q,"model":"alpha-ok","reasoningEffort":"medium"}`, upstream.URL+"/v1", secretKey)
	raw := doReq(http.MethodPost, "/api/v1/model-connection/config", savePayload, http.StatusOK)
	var info modelConnectionInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatal(err)
	}
	if !info.Configured || !info.HasAPIKey || !info.Persisted || info.Model != "alpha-ok" || info.ReasoningEffort != "medium" {
		t.Fatalf("unexpected saved info: %+v", info)
	}
	scriptBytes, err := os.ReadFile(runScript)
	if err != nil {
		t.Fatal(err)
	}
	scriptText := string(scriptBytes)
	wantEscaped := "export RESEARCH_MODEL_API_KEY='sk-test'\\''quoted$key'"
	if !strings.Contains(scriptText, wantEscaped) {
		t.Fatalf("run.sh did not safely single-quote API key:\n%s", scriptText)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(runScript); err != nil {
			t.Fatal(err)
		} else if perm := st.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("run.sh permissions %04o should restrict group/other access when API key is stored", perm)
		}
	}

	// 2. Reject keeping API key when switching to a different origin (SSRF / key-leak protection).
	crossOriginSave := fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","model":"alpha-ok","keepApiKey":true}`, otherHost.URL+"/v1")
	doReq(http.MethodPost, "/api/v1/model-connection/config", crossOriginSave, http.StatusBadRequest)

	crossOriginDiscover := fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","keepApiKey":true,"probeAll":false}`, otherHost.URL)
	doReq(http.MethodPost, "/api/v1/model-connection/discover", crossOriginDiscover, http.StatusBadRequest)

	// 3. Same-origin discover without /v1 auto-completes /v1; list-only mode skips chat probes.
	listOnlyPayload := fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","keepApiKey":true,"probeAll":false}`, upstream.URL)
	rawList := doReq(http.MethodPost, "/api/v1/model-connection/discover", listOnlyPayload, http.StatusOK)
	var listRes ModelDiscoverResult
	if err := json.Unmarshal([]byte(rawList), &listRes); err != nil {
		t.Fatal(err)
	}
	if !listRes.AutoCompletedV1 || listRes.ResolvedBaseURL != upstream.URL+"/v1" || listRes.Total != 3 || listRes.Tested != 0 {
		t.Fatalf("unexpected list-only discover result: %+v", listRes)
	}

	// 4. Discover with probeAll=true and maxProbe=2 tests only first 2 models and marks 3rd skipped.
	probePayload := fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","keepApiKey":true,"probeAll":true,"maxProbe":2}`, upstream.URL)
	rawProbe := doReq(http.MethodPost, "/api/v1/model-connection/discover", probePayload, http.StatusOK)
	var probeRes ModelDiscoverResult
	if err := json.Unmarshal([]byte(rawProbe), &probeRes); err != nil {
		t.Fatal(err)
	}
	if probeRes.Tested != 2 || probeRes.AvailableCount != 1 {
		t.Fatalf("unexpected probe discover result: %+v", probeRes)
	}
	if probeRes.Models[0].ID != "alpha-ok" || probeRes.Models[0].Status != "available" {
		t.Fatalf("expected available model sorted first, got %+v", probeRes.Models)
	}

	// 5. Clear config and verify run.sh exports are removed.
	clearRaw := doReq(http.MethodPost, "/api/v1/model-connection/config", `{"baseUrl":"","apiKey":"","model":"","keepApiKey":false}`, http.StatusOK)
	var cleared modelConnectionInfo
	if err := json.Unmarshal([]byte(clearRaw), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Configured || cleared.HasAPIKey {
		t.Fatalf("expected cleared config, got %+v", cleared)
	}
	afterClear, _ := os.ReadFile(runScript)
	if strings.Contains(string(afterClear), "RESEARCH_MODEL_") {
		t.Fatalf("expected RESEARCH_MODEL_* removed from run.sh, got:\n%s", string(afterClear))
	}
}

func TestDynamicModelConfigResumesQueuedAndUpdatesActiveWorker(t *testing.T) {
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

	startedHold := make(chan struct{})
	releaseHold := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	var sawV2 atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		var reqBody struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(rawBody, &reqBody)
		w.Header().Set("Content-Type", "text/event-stream")
		if reqBody.Model == "model-v1" && strings.Contains(string(rawBody), "hold-active") {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"# Working\"}}]}\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			startOnce.Do(func() { close(startedHold) })
			select {
			case <-releaseHold:
			case <-r.Context().Done():
				return
			}
		}
		if reqBody.Model == "model-v2" {
			sawV2.Store(true)
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"# Plan by %s\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reqBody.Model)
	}))
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseHold) })
		upstream.Close()
	})

	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseHold) })
		_ = store.Close()
	})

	project, _, err := store.createProject(context.Background(), createProjectInput{
		RequestID:  "dyn-hot-proj",
		Title:      "Hot reload model queue",
		TemplateID: "experiment",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a queued task present before any model was configured at startup.
	now := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(context.Background(), `
		INSERT INTO tasks (project_id, task_id, instruction, revision, status, created_at, inputs_json)
		VALUES (?, 'queued-before-config', 'Run pending study plan', 2, 'QUEUED', ?, '[]')
	`, project.ProjectID, now); err != nil {
		t.Fatal(err)
	}

	handler := NewDynamicHandler(store, nil, HandlerConfig{}, "", "")
	doJSON := func(method, path, body string, wantStatus int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, wantStatus, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	// 1. Hot-configure model-v1: previously queued task must resume and succeed automatically.
	doJSON(http.MethodPost, "/api/v1/model-connection/config",
		fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","model":"model-v1"}`, upstream.URL+"/v1"), http.StatusOK)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := store.db.QueryRow(`SELECT status FROM tasks WHERE project_id = ? AND task_id = 'queued-before-config'`, project.ProjectID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == taskSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued task was not resumed after dynamic model config update; status=%s", status)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 2. Keep an active worker busy on model-v1, hot-switch to model-v2, and queue a second task.
	tasksBase := projectsPath + "/" + project.ProjectID + "/tasks"
	var first, second struct {
		TaskID   string
		Revision int
		Status   string
	}
	if err := json.Unmarshal(doJSON(http.MethodPost, tasksBase, `{"requestId":"hot-1","instruction":"hold-active task"}`, http.StatusCreated), &first); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, tasksBase+"/"+first.TaskID+"/confirm", fmt.Sprintf(`{"requestId":"hot-c1","expectedRevision":%d}`, first.Revision), http.StatusAccepted)

	select {
	case <-startedHold:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for active task on model-v1")
	}

	// Hot-switch to model-v2 while worker is active.
	doJSON(http.MethodPost, "/api/v1/model-connection/config",
		fmt.Sprintf(`{"baseUrl":%q,"apiKey":"","model":"model-v2"}`, upstream.URL+"/v1"), http.StatusOK)

	if err := json.Unmarshal(doJSON(http.MethodPost, tasksBase, `{"requestId":"hot-2","instruction":"run with v2"}`, http.StatusCreated), &second); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, tasksBase+"/"+second.TaskID+"/confirm", fmt.Sprintf(`{"requestId":"hot-c2","expectedRevision":%d}`, second.Revision), http.StatusAccepted)

	releaseOnce.Do(func() { close(releaseHold) })

	deadline = time.Now().Add(5 * time.Second)
	for {
		var s1, s2, md2 string
		_ = store.db.QueryRow(`SELECT status FROM tasks WHERE project_id = ? AND task_id = ?`, project.ProjectID, first.TaskID).Scan(&s1)
		_ = store.db.QueryRow(`SELECT status, markdown FROM tasks WHERE project_id = ? AND task_id = ?`, project.ProjectID, second.TaskID).Scan(&s2, &md2)
		if s1 == taskSucceeded && s2 == taskSucceeded {
			if !sawV2.Load() || !strings.Contains(md2, "model-v2") {
				t.Fatalf("second task did not use hot-reloaded model-v2: sawV2=%v markdown=%q", sawV2.Load(), md2)
			}
			break
		}
		if s2 == taskFailed {
			t.Fatalf("second task failed after hot model switch (stale worker model?)")
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for tasks after hot model switch: s1=%s s2=%s", s1, s2)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
