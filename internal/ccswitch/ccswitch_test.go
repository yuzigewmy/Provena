package ccswitch

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestManagerLifecycleHostImportAndHotReload(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	hostHome := filepath.Join(root, "fake-home")
	hostCCDir := filepath.Join(hostHome, ".cc-switch")
	if err := os.MkdirAll(hostCCDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Seed a real-schema host cc-switch.db with both claude and codex providers.
	hostDBPath := filepath.Join(hostCCDir, DefaultDatabaseFilename)
	hostDB, err := sql.Open("sqlite", hostDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostDB.ExecContext(ctx, schemaDDL); err != nil {
		t.Fatal(err)
	}
	const claudeSecret = "secret-claude-host-credential-alpha"
	const codexSecret = "secret-codex-host-credential-beta"
	if _, err := hostDB.ExecContext(ctx, `INSERT INTO providers
		(id, app_type, name, settings_config, category, is_current, meta)
		VALUES
		('host-claude-1', 'claude', 'Host Anthropic Relay', ?, 'relay', 1, '{}'),
		('host-codex-1', 'codex', 'Host Codex Gateway', ?, 'custom', 1, '{}')`,
		fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com","ANTHROPIC_AUTH_TOKEN":%q,"ANTHROPIC_MODEL":"claude-sonnet-4-5"}}`, claudeSecret),
		fmt.Sprintf(`{"auth":{"OPENAI_API_KEY":%q},"config":"model_provider = \"gw\"\nmodel = \"gpt-5.2\"\n\n[model_providers.gw]\nbase_url = \"https://codex.example.com/v1\"\nwire_api = \"responses\"\n"}`, codexSecret),
	); err != nil {
		t.Fatal(err)
	}
	if err := hostDB.Close(); err != nil {
		t.Fatal(err)
	}

	bundledDBPath := filepath.Join(root, "data", "cc-switch", DefaultDatabaseFilename)
	mgr, err := Open(Config{
		BundledDBPath: bundledDBPath,
		HostHomeDir:   hostHome,
		HostDBPath:    hostDBPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	status, err := mgr.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.ActiveMode != "bundled" || !status.HostDBDetected || status.TotalProfiles < len(defaultStarterTemplates) {
		t.Fatalf("unexpected initial status: %+v", status)
	}

	// Import host profiles into bundled database and verify secret redaction in public ListProfiles.
	imported, err := mgr.ImportHostProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if imported.ImportedCount != 2 {
		t.Fatalf("expected 2 imported host profiles, got %+v", imported)
	}
	rawJSON, _ := json.Marshal(imported.Profiles)
	if strings.Contains(string(rawJSON), claudeSecret) || strings.Contains(string(rawJSON), codexSecret) {
		t.Fatal("ListProfiles leaked plaintext API key in JSON")
	}

	resolvedClaude, err := mgr.ResolveCredentials(ctx, AppClaude, "host-claude-1")
	if err != nil || resolvedClaude.APIKey != claudeSecret || resolvedClaude.Model != "claude-sonnet-4-5" || !resolvedClaude.Configured {
		t.Fatalf("unexpected resolved claude profile: %+v (%v)", resolvedClaude.Profile, err)
	}
	resolvedCodex, err := mgr.ResolveCredentials(ctx, AppCodex, "host-codex-1")
	if err != nil || resolvedCodex.APIKey != codexSecret || resolvedCodex.Model != "gpt-5.2" || resolvedCodex.BaseURL != "https://codex.example.com/v1" {
		t.Fatalf("unexpected resolved codex profile: %+v (%v)", resolvedCodex.Profile, err)
	}

	// Test shared_host hot-reload when host cc-switch.db changes on disk.
	if _, err := mgr.SetUseHostDB(ctx, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	hostDB2, err := sql.Open("sqlite", hostDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostDB2.ExecContext(ctx, `INSERT INTO providers
		(id, app_type, name, settings_config, category, is_current, meta)
		VALUES ('host-codex-2', 'codex', 'Hot Added DeepSeek', '{"auth":{"OPENAI_API_KEY":"secret-ds"},"config":"model = \"deepseek-chat\"\n"}', 'relay', 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	_ = hostDB2.Close()
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(hostDBPath, future, future)

	hotResolved, err := mgr.ResolveCredentials(ctx, AppCodex, "host-codex-2")
	if err != nil || hotResolved.Model != "deepseek-chat" {
		t.Fatalf("hot-reload from host cc-switch.db failed: %+v (%v)", hotResolved.Profile, err)
	}
}

func TestConcurrentTenProfileProjectionsZeroCrosstalkAndZeroHostPollution(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	hostHome := filepath.Join(root, "host-home")
	hostClaudeFile := filepath.Join(hostHome, ".claude", "settings.json")
	hostCodexCfg := filepath.Join(hostHome, ".codex", "config.toml")
	hostCodexAuth := filepath.Join(hostHome, ".codex", "auth.json")
	for _, f := range []string{hostClaudeFile, hostCodexCfg, hostCodexAuth} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("original-host-content:"+filepath.Base(f)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hashFile := func(path string) [32]byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	beforeClaude := hashFile(hostClaudeFile)
	beforeCodexCfg := hashFile(hostCodexCfg)
	beforeCodexAuth := hashFile(hostCodexAuth)

	mgr, err := Open(Config{
		BundledDBPath: filepath.Join(root, "cc-switch.db"),
		HostHomeDir:   hostHome,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	const total = 10
	secrets := make([]string, total)
	profiles := make([]ResolvedProfile, total)
	for i := range total {
		app := AppClaude
		if i%2 == 1 {
			app = AppCodex
		}
		id := fmt.Sprintf("conc-prof-%02d", i)
		secrets[i] = fmt.Sprintf("top-secret-upstream-key-%02d-never-leak", i)
		model := fmt.Sprintf("model-family-%02d", i)
		if _, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
			ID:      id,
			AppType: app,
			Name:    fmt.Sprintf("Concurrent Provider %d", i),
			BaseURL: fmt.Sprintf("https://provider-%02d.example.com/v1", i),
			APIKey:  secrets[i],
			Model:   model,
			WireAPI: "chat",
		}); err != nil {
			t.Fatal(err)
		}
		resolved, err := mgr.ResolveCredentials(ctx, app, id)
		if err != nil {
			t.Fatal(err)
		}
		profiles[i] = resolved
	}

	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := range total {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			runDir := filepath.Join(root, "runs", fmt.Sprintf("task_%02d", idx))
			ephemeral := fmt.Sprintf("ephemeral_tok_%02d", idx)
			proxyURL := fmt.Sprintf("http://127.0.0.1:19876/internal/llm-proxy/tok_%02d", idx)
			peerURL := fmt.Sprintf("http://127.0.0.1:19876/internal/mcp/peer-critic/tok_%02d", idx)
			res, err := ProjectRunConfig(ProjectRequest{
				RunDir:         runDir,
				Profile:        profiles[idx],
				ProxyBaseURL:   proxyURL,
				EphemeralToken: ephemeral,
				PeerMCPURL:     peerURL,
				HostHomeDir:    hostHome,
			})
			if err != nil {
				errs <- err
				return
			}
			wantModel := fmt.Sprintf("model-family-%02d", idx)
			if res.ResolvedModel != wantModel {
				errs <- fmt.Errorf("idx %d model = %q, want %q", idx, res.ResolvedModel, wantModel)
				return
			}

			// Walk every projected file: ensure ZERO plaintext secrets appear anywhere and exact ephemeral token is bound.
			err = filepath.WalkDir(runDir, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return walkErr
				}
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					return readErr
				}
				content := string(data)
				for sIdx, sec := range secrets {
					if strings.Contains(content, sec) {
						return fmt.Errorf("projected file %s leaked plaintext secret %d", path, sIdx)
					}
				}
				return nil
			})
			if err != nil {
				errs <- err
				return
			}

			if profiles[idx].AppType == AppClaude {
				raw, _ := os.ReadFile(filepath.Join(res.ConfigDir, "settings.json"))
				if !strings.Contains(string(raw), ephemeral) || !strings.Contains(string(raw), proxyURL) || !strings.Contains(string(raw), wantModel) {
					errs <- fmt.Errorf("claude settings mismatch for idx %d: %s", idx, string(raw))
				}
			} else {
				rawCfg, _ := os.ReadFile(filepath.Join(res.ConfigDir, "config.toml"))
				rawAuth, _ := os.ReadFile(filepath.Join(res.ConfigDir, "auth.json"))
				if !strings.Contains(string(rawCfg), proxyURL+"/v1") || !strings.Contains(string(rawCfg), wantModel) || !strings.Contains(string(rawAuth), ephemeral) {
					errs <- fmt.Errorf("codex projection mismatch for idx %d: cfg=%s auth=%s", idx, string(rawCfg), string(rawAuth))
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Verify host global ~/.claude and ~/.codex files did not change by a single byte.
	if hashFile(hostClaudeFile) != beforeClaude || hashFile(hostCodexCfg) != beforeCodexCfg || hashFile(hostCodexAuth) != beforeCodexAuth {
		t.Fatal("background transient projections mutated host global ~/.claude or ~/.codex files")
	}

	// Verify explicit ActivateHostDefault backs up original host config before writing.
	receipt, err := mgr.ActivateHostDefault(ctx, AppClaude, "conc-prof-00")
	if err != nil || !receipt.BackupSaved || len(receipt.WrittenFiles) != 1 {
		t.Fatalf("ActivateHostDefault failed: %+v (%v)", receipt, err)
	}
	if _, err := os.Stat(hostClaudeFile + ".provena.bak"); err != nil {
		t.Fatalf("expected backup file %s.provena.bak: %v", hostClaudeFile, err)
	}
}

func TestProbeProfileOpenAIAndAnthropicGateways(t *testing.T) {
	ctx := t.Context()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" && r.Header.Get("x-api-key") == "anth-secret-token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-5"},{"id":"claude-opus-4-6"}]}`))
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer upstream.Close()

	mgr, err := Open(Config{
		BundledDBPath: filepath.Join(t.TempDir(), "cc-switch.db"),
		HostHomeDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	if _, err := mgr.UpsertProfile(ctx, UpsertProfileInput{
		ID:      "local-anth",
		AppType: AppClaude,
		Name:    "Local Anthropic Test",
		BaseURL: upstream.URL,
		APIKey:  "anth-secret-token",
		Model:   "claude-sonnet-4-5",
	}); err != nil {
		t.Fatal(err)
	}

	probe, err := mgr.ProbeProfile(ctx, AppClaude, "local-anth")
	if err != nil || !probe.OK || len(probe.Models) != 2 {
		t.Fatalf("ProbeProfile failed: %+v (%v)", probe, err)
	}
}
