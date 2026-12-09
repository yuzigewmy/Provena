package ccswitch

import (
	"context"
	"database/sql"
	"fmt"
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

func TestImportFromHostCCSwitchDBCompatSchema(t *testing.T) {
	ctx := context.Background()
	hostDir := t.TempDir()
	hostDBPath := filepath.Join(hostDir, "cc-switch.db")
	hostDB, err := sql.Open("sqlite", hostDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostDB.Exec(ccSwitchSchema); err != nil {
		t.Fatal(err)
	}
	// Insert real-schema claude and codex entries matching host ~/.cc-switch/cc-switch.db.
	_, err = hostDB.Exec(`INSERT INTO providers (id, app_type, name, settings_config, is_current) VALUES
		('host-claude', 'claude', 'Host Claude', '{"env":{"ANTHROPIC_BASE_URL":"https://c.example.com","ANTHROPIC_AUTH_TOKEN":"host-claude-secret","ANTHROPIC_MODEL":"claude-sonnet-4-5"}}', 1),
		('host-codex', 'codex', 'Host Codex', '{"auth":{"OPENAI_API_KEY":"host-codex-secret"},"config":"model_provider = \"openai\"\nmodel = \"gpt-5.2\"\n[model_providers.openai]\nbase_url = \"https://o.example.com/v1\"\nwire_api = \"responses\"\n"}', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = hostDB.Close()

	mgr, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mgr.SetHostDBPath(hostDBPath)

	status := mgr.HostStatus(ctx)
	if !status.HostExists || status.HostProfiles != 2 {
		t.Fatalf("unexpected host status: %+v", status)
	}

	imported, err := mgr.ImportFromHostDB(ctx)
	if err != nil || imported != 2 {
		t.Fatalf("expected 2 imported profiles, got %d (%v)", imported, err)
	}

	hc, err := mgr.ResolveProfile(ctx, "host-claude", AppClaude)
	if err != nil || hc.BaseURL != "https://c.example.com" || hc.Model != "claude-sonnet-4-5" || hc.APIKey != "host-claude-secret" {
		t.Fatalf("unexpected imported host-claude: %+v (%v)", hc, err)
	}
	hx, err := mgr.ResolveProfile(ctx, "host-codex", AppCodex)
	if err != nil || hx.BaseURL != "https://o.example.com/v1" || hx.Model != "gpt-5.2" || hx.WireAPI != "responses" || hx.APIKey != "host-codex-secret" {
		t.Fatalf("unexpected imported host-codex: %+v (%v)", hx, err)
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
				HostHomeDir:     fakeHostHome,
			})
			if err != nil {
				errs <- err
				return
			}
			defer proj.Cleanup()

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
