package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
