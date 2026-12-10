package executor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSanitizedEnvStripsHostSecretsAndForcesHeadless(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/user",
		"RESEARCH_MODEL_API_KEY=secret-value-1",
		"ANTHROPIC_AUTH_TOKEN=secret-value-2",
		"OPENAI_API_KEY=secret-value-3",
		"GITHUB_TOKEN=secret-value-4",
		"PROVENA_INTERNAL=secret-value-5",
	}
	env := SanitizedEnv(parent, map[string]string{
		"CLAUDE_CONFIG_DIR": "/tmp/run/.claude-home",
	}, "/opt/runtime/node/bin")

	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"secret-value-1", "secret-value-2", "secret-value-3", "secret-value-4", "secret-value-5"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("SanitizedEnv leaked forbidden secret %q in:\n%s", forbidden, joined)
		}
	}
	for _, want := range []string{"CI=1", "TERM=dumb", "NO_COLOR=1", "CLAUDE_CONFIG_DIR=/tmp/run/.claude-home", "PATH=/opt/runtime/node/bin" + string(os.PathListSeparator)} {
		if !strings.Contains(joined, want) {
			t.Fatalf("SanitizedEnv missing %q in:\n%s", want, joined)
		}
	}
}

func TestProcessTreeKillsGrandchildrenOnCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix PGID grandchild kill test")
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Spawn a shell that spawns a background sleep grandchild and records its PID.
	cmd := exec.Command("sh", "-c", "sleep 30 & echo $! > '"+pidFile+"'; wait")
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunProcessTree(ctx, cmd)
	}()

	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(pidFile)
		if err == nil {
			if parsed, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && parsed > 0 {
				childPID = parsed
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("grandchild process did not write its PID")
	}

	startCancel := time.Now()
	cancel()
	select {
	case <-errCh:
	case <-time.After(3 * time.Second):
		t.Fatal("RunProcessTree did not return promptly after cancel")
	}
	if elapsed := time.Since(startCancel); elapsed > 2*time.Second {
		t.Fatalf("process tree cancellation too slow: %v", elapsed)
	}

	// Verify grandchild is dead.
	time.Sleep(50 * time.Millisecond)
	child, err := os.FindProcess(childPID)
	if err == nil {
		err = child.Signal(syscall.Signal(0))
		_ = child.Release()
	}
	if !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("expected grandchild PID %d to be dead (ESRCH), got %v", childPID, err)
	}
}

func TestIdleWatchdogTriggersWhenSilentAndResetsOnTouch(t *testing.T) {
	workDir := t.TempDir()
	ctx, wd, stop := StartIdleWatchdog(context.Background(), 200*time.Millisecond, workDir)
	defer stop()

	// Keep touching past the idle timeout to verify it does NOT fire prematurely.
	for i := 0; i < 4; i++ {
		time.Sleep(70 * time.Millisecond)
		wd.Touch()
		if ctx.Err() != nil {
			t.Fatalf("watchdog fired despite active Touch() at iter %d", i)
		}
	}

	// Now go silent and expect cancellation.
	select {
	case <-ctx.Done():
		if !wd.Triggered() {
			t.Fatal("expected watchdog.Triggered() == true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog failed to cancel silent run")
	}
}

func TestCredentialProxyZeroSecretAndInstantRevocation(t *testing.T) {
	var (
		gotAuth     string
		gotXAPIKey  string
		gotPath     string
		realSecret  = "real-upstream-provider-token-998877"
		dispatchCnt int
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotXAPIKey = r.Header.Get("x-api-key")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	proxy := NewCredentialProxy("")
	if _, err := proxy.StartStandalone(); err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	lease, err := proxy.RegisterRun(ProxyTarget{
		RunID:           "run-1",
		ProviderKind:    "anthropic",
		UpstreamBaseURL: upstream.URL + "/v1",
		APIKey:          realSecret,
		MaxRequests:     2,
		OnDispatch: func(_ context.Context) error {
			dispatchCnt++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Subprocess only sees ephemeral token, never real secret.
	if strings.Contains(lease.BaseURL, realSecret) || strings.Contains(lease.AuthSecret, realSecret) {
		t.Fatal("lease leaked real API key")
	}

	// Call with /v1/messages and ensure /v1 is NOT duplicated into /v1/v1/messages.
	req, _ := http.NewRequest(http.MethodPost, lease.BaseURL+"/v1/messages", strings.NewReader(`{}`))
	req.Header.Set("x-api-key", lease.AuthSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("unexpected proxy response: %d %s", resp.StatusCode, string(body))
	}
	if gotAuth != "Bearer "+realSecret || gotXAPIKey != realSecret {
		t.Fatalf("upstream did not receive injected secret: auth=%q x-api-key=%q", gotAuth, gotXAPIKey)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("expected deduplicated path /v1/messages, got %q", gotPath)
	}
	if dispatchCnt != 1 {
		t.Fatalf("expected OnDispatch count=1, got %d", dispatchCnt)
	}

	// Wrong ephemeral secret is rejected.
	badReq, _ := http.NewRequest(http.MethodPost, lease.BaseURL+"/v1/messages", strings.NewReader(`{}`))
	badReq.Header.Set("x-api-key", "ephemeral_wrong")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for mismatched ephemeral secret, got %d", badResp.StatusCode)
	}

	// Revoke immediately invalidates the run token.
	lease.Revoke()
	revokedReq, _ := http.NewRequest(http.MethodPost, lease.BaseURL+"/v1/messages", strings.NewReader(`{}`))
	revokedReq.Header.Set("x-api-key", lease.AuthSecret)
	revokedResp, err := http.DefaultClient.Do(revokedReq)
	if err != nil {
		t.Fatal(err)
	}
	revokedResp.Body.Close()
	if revokedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after Revoke(), got %d", revokedResp.StatusCode)
	}
}
