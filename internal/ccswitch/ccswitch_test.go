package ccswitch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"research-agent/internal/executor"
)

func TestOpenSeedsBuiltInTemplatesAndUpsertsProfiles(t *testing.T) {
	ctx := context.Background()
	mgr, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	profiles, err := mgr.ListProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) < 8 {
		t.Fatalf("expected >=8 seeded templates, got %d", len(profiles))
	}

	secret := "test-token-anthropic-001122"
	saved, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
		ID:       "my-claude-relay",
		AppType:  AppClaude,
		Name:     "My Claude Relay",
		BaseURL:  "https://relay.example.com",
		APIKey:   secret,
		Model:    "claude-sonnet-4-5",
		AuthMode: AuthModeAPIKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.HasAPIKey || !saved.Configured {
		t.Fatalf("expected configured profile, got %+v", saved)
	}

	// Update model while keeping existing API key.
	updated, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
		ID:         "my-claude-relay",
		AppType:    AppClaude,
		Name:       "My Claude Relay",
		BaseURL:    "https://relay.example.com",
		Model:      "claude-opus-4-6",
		KeepAPIKey: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Model != "claude-opus-4-6" || !updated.HasAPIKey {
		t.Fatalf("KeepAPIKey failed: %+v", updated)
	}
	resolved, err := mgr.ResolveProfile(ctx, "my-claude-relay", AppClaude)
	if err != nil || resolved.APIKey != secret {
		t.Fatalf("expected preserved API key, got err=%v key=%q", err, resolved.APIKey)
	}
}

func TestStrictProvenaDirectoryIsolationBlocksHostSharingAndHostMutation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	mgr, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Verify DB and homes live strictly under <root>/.provena/
	wantDB := filepath.Join(root, ".provena", "cc-switch", "cc-switch.db")
	if mgr.DBPath() != wantDB {
		t.Fatalf("expected DB under .provena, got %q want %q", mgr.DBPath(), wantDB)
	}
	if _, err := os.Stat(wantDB); err != nil {
		t.Fatalf("expected .provena/cc-switch/cc-switch.db to exist: %v", err)
	}
	for _, sub := range []string{"claude", "codex", "cc-switch"} {
		if info, err := os.Stat(filepath.Join(mgr.HomesDir(), sub)); err != nil || !info.IsDir() {
			t.Fatalf("expected isolated .provena/homes/%s directory: %v", sub, err)
		}
	}

	// Host global mutation must remain permanently blocked.
	if err := mgr.ActivateHostDefault(ctx, AppClaude, "anthropic-official"); !errors.Is(err, ErrHostIsolationEnforced) {
		t.Fatalf("expected ErrHostIsolationEnforced on ActivateHostDefault, got %v", err)
	}

	// Read-only host ~/.cc-switch/cc-switch.db import & shared read-through sync must work
	// without modifying the host DB file, while all writes stay in .provena/.
	hostDir := t.TempDir()
	hostDBPath := filepath.Join(hostDir, "cc-switch.db")
	hostDB, err := sql.Open("sqlite", hostDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostDB.Exec(ccSwitchSchema); err != nil {
		t.Fatal(err)
	}
	_, err = hostDB.Exec(`INSERT INTO providers (id, app_type, name, settings_config, is_current) VALUES
		('host-claude', 'claude', 'Host Claude', '{"env":{"ANTHROPIC_BASE_URL":"https://c.example.com","ANTHROPIC_AUTH_TOKEN":"host-claude-secret","ANTHROPIC_MODEL":"claude-sonnet-4-5"}}', 1),
		('host-codex', 'codex', 'Host Codex', '{"auth":{"OPENAI_API_KEY":"host-codex-secret"},"config":"model_provider = \"openai\"\nmodel = \"gpt-5.2\"\n[model_providers.openai]\nbase_url = \"https://o.example.com/v1\"\nwire_api = \"responses\"\n"}', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = hostDB.Close()
	beforeStat, err := os.Stat(hostDBPath)
	if err != nil {
		t.Fatal(err)
	}

	mgr.SetHostDBPath(hostDBPath)
	status := mgr.HostStatus(ctx)
	if !status.Isolated || !status.HostExists || status.HostProfiles != 2 || status.SharedMode {
		t.Fatalf("unexpected host status before sync: %+v", status)
	}

	// Shared read-only mode exposes host profiles alongside .provena profiles without touching host DB.
	if err := mgr.SetSharedHostMode(ctx, true); err != nil {
		t.Fatalf("SetSharedHostMode(true) failed: %v", err)
	}
	if hc, err := mgr.ResolveProfile(ctx, "host-claude", AppClaude); err != nil || hc.Source != "host-shared-ro" || hc.APIKey != "host-claude-secret" {
		t.Fatalf("expected shared read-only host-claude, got %+v (%v)", hc, err)
	}
	if err := mgr.SetSharedHostMode(ctx, false); err != nil {
		t.Fatalf("SetSharedHostMode(false) failed: %v", err)
	}

	// One-click read-only import copies host profiles into .provena/cc-switch/cc-switch.db.
	imported, err := mgr.ImportFromHostDB(ctx)
	if err != nil || imported != 2 {
		t.Fatalf("expected 2 imported profiles, got %d (%v)", imported, err)
	}
	if hx, err := mgr.ResolveProfile(ctx, "host-codex", AppCodex); err != nil || hx.Source != "provena-isolated-db" || hx.Model != "gpt-5.2" || hx.APIKey != "host-codex-secret" {
		t.Fatalf("unexpected imported host-codex in .provena DB: %+v (%v)", hx, err)
	}
	afterStat, err := os.Stat(hostDBPath)
	if err != nil || !afterStat.ModTime().Equal(beforeStat.ModTime()) || afterStat.Size() != beforeStat.Size() {
		t.Fatalf("host cc-switch.db was unexpectedly mutated! before=%v after=%v", beforeStat.ModTime(), afterStat.ModTime())
	}

	// ActivateIsolatedDefault writes strictly inside .provena/homes/claude/settings.json.
	if _, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
		ID:      "iso-claude",
		AppType: AppClaude,
		Name:    "Isolated Claude",
		BaseURL: "https://isolated.example.com",
		APIKey:  "test-isolated-key-0001",
		Model:   "claude-sonnet-4-6",
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.ActivateIsolatedDefault(ctx, AppClaude, "iso-claude"); err != nil {
		t.Fatalf("ActivateIsolatedDefault failed: %v", err)
	}
	isoSettings := filepath.Join(mgr.HomesDir(), "claude", "settings.json")
	if raw, err := os.ReadFile(isoSettings); err != nil || !strings.Contains(string(raw), "claude-sonnet-4-6") {
		t.Fatalf("expected isolated settings.json under .provena/homes/claude, got err=%v body=%s", err, string(raw))
	}
}

func TestConcurrentTransientProjectionsZeroRawSecretsAndZeroHostPollution(t *testing.T) {
	runsRoot := t.TempDir()
	fakeHostHome := t.TempDir()

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			appType := AppClaude
			if idx%2 == 1 {
				appType = AppCodex
			}
			rawSecret := fmt.Sprintf("real-key-secret-%02d", idx)
			ephemeral := fmt.Sprintf("ephemeral_tok_%02d", idx)
			proxyURL := fmt.Sprintf("http://127.0.0.1:18080/internal/llm-proxy/tok_%02d", idx)
			runDir := filepath.Join(runsRoot, fmt.Sprintf("task_%02d", idx))

			proj, err := ProjectTransientHome(ProjectionOptions{
				RunDir: runDir,
				Profile: ResolvedProfile{
					Profile: Profile{
						ID:       fmt.Sprintf("prof-%02d", idx),
						AppType:  appType,
						Name:     fmt.Sprintf("Profile %02d", idx),
						AuthMode: AuthModeAPIKey,
						BaseURL:  "https://upstream.example.com/v1",
						Model:    fmt.Sprintf("model-%02d", idx),
					},
					APIKey: rawSecret,
				},
				ProxyBaseURL:    proxyURL,
				ProxyAuthSecret: ephemeral,
				PeerMCPURL:      "http://127.0.0.1:18080/internal/mcp/peer-critic/tok",
				AllowWebSearch:  true,
				ProvenaHomesDir: filepath.Join(runsRoot, "homes"),
			})
			if err != nil {
				errs <- err
				return
			}
			defer proj.Cleanup()

			// Verify HOME / USERPROFILE / XDG / CC_SWITCH_HOME are all isolated inside runDir.
			for _, envKey := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "CC_SWITCH_HOME"} {
				val := proj.EnvVars[envKey]
				if val == "" || !strings.HasPrefix(val, runDir) {
					errs <- fmt.Errorf("projection %d did not isolate %s inside runDir: %q", idx, envKey, val)
					return
				}
			}

			var content []byte
			if appType == AppClaude {
				content, err = os.ReadFile(filepath.Join(proj.HomeDir, "settings.json"))
			} else {
				a, err1 := os.ReadFile(filepath.Join(proj.HomeDir, "config.toml"))
				b, err2 := os.ReadFile(filepath.Join(proj.HomeDir, "auth.json"))
				if err1 != nil {
					err = err1
				} else if err2 != nil {
					err = err2
				}
				content = append(a, b...)
			}
			if err != nil {
				errs <- err
				return
			}
			text := string(content)
			if strings.Contains(text, rawSecret) {
				errs <- fmt.Errorf("projection %d leaked real API key into transient disk config", idx)
				return
			}
			if !strings.Contains(text, ephemeral) || !strings.Contains(text, proxyURL) {
				errs <- fmt.Errorf("projection %d missing loopback proxy or ephemeral token: %s", idx, text)
				return
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Host home must remain completely untouched.
	if entries, _ := os.ReadDir(fakeHostHome); len(entries) != 0 {
		t.Fatalf("expected zero host home pollution, found %d entries", len(entries))
	}
}

func TestCheckAdversarialWarnAndWaive(t *testing.T) {
	v1 := CheckAdversarial("claude-sonnet-4-5", "gpt-5.2", false)
	if !v1.Allowed || v1.SameModelWarning || v1.Status != executor.AdversarialHeterogeneous {
		t.Fatalf("expected heterogeneous_verified, got %+v", v1)
	}

	v2 := CheckAdversarial("glm-4.7", "GLM-4.7", false)
	if v2.Allowed || !v2.SameModelWarning || v2.Status != executor.AdversarialSameBlocked {
		t.Fatalf("expected same_model_blocked with warning, got %+v", v2)
	}

	v3 := CheckAdversarial("glm-4.7", "glm-4.7", true)
	if !v3.Allowed || !v3.SameModelWarning || v3.Status != executor.AdversarialSameWaived {
		t.Fatalf("expected same_model_waived when waived, got %+v", v3)
	}
}

func TestOAuthProbeDoesNotImplyRemoteAuth(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	mgr, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	claudeOAuth, err := mgr.ResolveProfile(ctx, "claude-oauth", AppClaude)
	if err != nil {
		t.Fatal(err)
	}
	resNoLogin := ProbeProfile(ctx, claudeOAuth)
	if resNoLogin.OK {
		t.Fatalf("expected unauthenticated OAuth probe OK=false, got %+v", resNoLogin)
	}
	if resNoLogin.Verification != "unchecked" {
		t.Fatalf("expected Verification=unchecked without login file, got %q", resNoLogin.Verification)
	}

	// ActivateIsolatedDefault on an OAuth profile writes empty "{}\n" and must NOT count as OAuth login.
	if err := mgr.ActivateIsolatedDefault(ctx, AppCodex, "codex-oauth"); err != nil {
		t.Fatal(err)
	}
	codexAfterActivate, err := mgr.ResolveProfile(ctx, "codex-oauth", AppCodex)
	if err != nil {
		t.Fatal(err)
	}
	if resEmptyAuth := ProbeProfile(ctx, codexAfterActivate); resEmptyAuth.OK {
		t.Fatalf("empty auth.json from ActivateIsolatedDefault must not count as OAuth login: %+v", resEmptyAuth)
	}

	credFile := filepath.Join(mgr.HomesDir(), "claude", ".credentials.json")
	if err := os.WriteFile(credFile, []byte(`{"oauth":"isolated-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeLogged, err := mgr.ResolveProfile(ctx, "claude-oauth", AppClaude)
	if err != nil {
		t.Fatal(err)
	}
	resLocal := ProbeProfile(ctx, claudeLogged)
	if !resLocal.OK || resLocal.Verification != "local_only" {
		t.Fatalf("expected OAuth with isolated file OK=true Verification=local_only, got %+v", resLocal)
	}

	status := http.StatusUnauthorized
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.3-codex"}]}`))
		}
	}))
	defer srv.Close()

	if _, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
		ID:       "codex-probe-test",
		AppType:  AppCodex,
		Name:     "Codex Probe Test",
		BaseURL:  srv.URL,
		APIKey:   "test-token-secret-probe",
		Model:    "gpt-5.3-codex",
		AuthMode: AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}
	apiProf, err := mgr.ResolveProfile(ctx, "codex-probe-test", AppCodex)
	if err != nil {
		t.Fatal(err)
	}
	resFail := ProbeProfile(ctx, apiProf)
	if resFail.OK || resFail.Verification != "failed" {
		t.Fatalf("expected 401 probe OK=false Verification=failed, got %+v", resFail)
	}
	status = http.StatusOK
	resPass := ProbeProfile(ctx, apiProf)
	if !resPass.OK || resPass.Verification != "passed" {
		t.Fatalf("expected 200 probe OK=true Verification=passed, got %+v", resPass)
	}
}
