package ccswitch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProjectionOptions controls per-task transient configuration generation.
// When ProxyBaseURL and ProxyAuthSecret are set (default for API key profiles),
// zero real API keys are written to the transient directory.
type ProjectionOptions struct {
	RunDir          string
	Profile         ResolvedProfile
	ProxyBaseURL    string // e.g. http://127.0.0.1:8080/internal/llm-proxy/<token>
	ProxyAuthSecret string // e.g. ephemeral_<token>
	PeerMCPURL      string // Optional: http://127.0.0.1:8080/internal/mcp/peer-critic/<token>
	AllowWebSearch  bool
	HostHomeDir     string // Optional override for testing OAuth credential projection
}

// TransientProjection holds the isolated config root and subprocess env vars for one run.
type TransientProjection struct {
	HomeDir string
	EnvVars map[string]string
	Cleanup func() error
}

// ProjectTransientHome materializes an isolated .claude-home or .codex-home under
// opts.RunDir without touching host global ~/.claude or ~/.codex.
func ProjectTransientHome(opts ProjectionOptions) (TransientProjection, error) {
	if strings.TrimSpace(opts.RunDir) == "" {
		return TransientProjection{}, fmt.Errorf("run directory is required for transient projection")
	}
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if hostHome == "" {
		hostHome, _ = os.UserHomeDir()
	}

	if opts.Profile.AppType == AppClaude {
		claudeHome := filepath.Join(opts.RunDir, ".claude-home")
		if err := os.MkdirAll(claudeHome, 0o700); err != nil {
			return TransientProjection{}, err
		}
		settingsBytes := buildClaudeSettingsJSON(opts.Profile, opts.ProxyBaseURL, opts.ProxyAuthSecret, opts.PeerMCPURL, opts.AllowWebSearch)
		if err := os.WriteFile(filepath.Join(claudeHome, "settings.json"), settingsBytes, 0o600); err != nil {
			return TransientProjection{}, err
		}
		if opts.Profile.AuthMode == AuthModeOAuth && hostHome != "" {
			hostCred := filepath.Join(hostHome, ".claude", ".credentials.json")
			if info, err := os.Stat(hostCred); err == nil && !info.IsDir() {
				_ = os.Symlink(hostCred, filepath.Join(claudeHome, ".credentials.json"))
			}
		}
		return TransientProjection{
			HomeDir: claudeHome,
			EnvVars: map[string]string{
				"CLAUDE_CONFIG_DIR": claudeHome,
			},
			Cleanup: func() error { return os.RemoveAll(claudeHome) },
		}, nil
	}

	codexHome := filepath.Join(opts.RunDir, ".codex-home")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return TransientProjection{}, err
	}
	tomlBytes, authBytes := buildCodexFiles(opts.Profile, opts.ProxyBaseURL, opts.ProxyAuthSecret)
	if opts.Profile.AuthMode == AuthModeOAuth && hostHome != "" {
		// Reuse host cc-switch codex-login-stash.json or ~/.codex/auth.json if present.
		for _, candidate := range []string{
			filepath.Join(hostHome, ".cc-switch", "codex-login-stash.json"),
			filepath.Join(hostHome, ".codex", "auth.json"),
		} {
			if raw, err := os.ReadFile(candidate); err == nil && len(raw) > 2 {
				authBytes = raw
				break
			}
		}
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), tomlBytes, 0o600); err != nil {
		return TransientProjection{}, err
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), authBytes, 0o600); err != nil {
		return TransientProjection{}, err
	}
	return TransientProjection{
		HomeDir: codexHome,
		EnvVars: map[string]string{
			"CODEX_HOME": codexHome,
		},
		Cleanup: func() error { return os.RemoveAll(codexHome) },
	}, nil
}

func buildClaudeSettingsJSON(p ResolvedProfile, proxyBaseURL, proxySecret, peerMCPURL string, allowWebSearch bool) []byte {
	env := map[string]string{}
	for k, v := range p.ExtraEnv {
		// Never copy stray secret keys into transient env when proxy is active.
		if proxyBaseURL != "" && (strings.Contains(strings.ToUpper(k), "KEY") || strings.Contains(strings.ToUpper(k), "TOKEN")) {
			continue
		}
		env[k] = v
	}

	if p.AuthMode != AuthModeOAuth {
		if proxyBaseURL != "" && proxySecret != "" {
			// Zero-secret loopback proxy projection: real API key stays in Go host memory.
			env["ANTHROPIC_BASE_URL"] = strings.TrimRight(proxyBaseURL, "/")
			env["ANTHROPIC_AUTH_TOKEN"] = proxySecret
		} else {
			if p.BaseURL != "" {
				env["ANTHROPIC_BASE_URL"] = p.BaseURL
			}
			if p.APIKey != "" {
				env["ANTHROPIC_AUTH_TOKEN"] = p.APIKey
			}
		}
	}
	if p.Model != "" {
		env["ANTHROPIC_MODEL"] = p.Model
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = p.Model
	}

	settings := map[string]any{
		"env": env,
	}
	if !allowWebSearch {
		settings["permissions"] = map[string]any{
			"deny": []string{"WebSearch", "WebFetch"},
		}
	}
	if strings.TrimSpace(peerMCPURL) != "" {
		settings["mcpServers"] = map[string]any{
			"provena-peer-critic": map[string]any{
				"type": "http",
				"url":  peerMCPURL,
			},
		}
	}
	raw, _ := json.MarshalIndent(settings, "", "  ")
	return append(raw, '\n')
}

func buildCodexFiles(p ResolvedProfile, proxyBaseURL, proxySecret string) (tomlBytes []byte, authBytes []byte) {
	providerKey := slugifyID(p.ID)
	if providerKey == "" {
		providerKey = "provena"
	}
	wireAPI := strings.TrimSpace(p.WireAPI)
	if wireAPI == "" {
		wireAPI = "responses"
	}
	baseURL := strings.TrimSpace(p.BaseURL)
	authKey := p.APIKey
	if p.AuthMode != AuthModeOAuth && proxyBaseURL != "" && proxySecret != "" {
		// Zero-secret loopback proxy projection.
		baseURL = strings.TrimRight(proxyBaseURL, "/") + "/v1"
		authKey = proxySecret
	}

	var tomlBuf strings.Builder
	fmt.Fprintf(&tomlBuf, "model_provider = %q\n", providerKey)
	if p.Model != "" {
		fmt.Fprintf(&tomlBuf, "model = %q\n", p.Model)
	}
	fmt.Fprintf(&tomlBuf, "\n[model_providers.%s]\n", providerKey)
	fmt.Fprintf(&tomlBuf, "name = %q\n", p.Name)
	if baseURL != "" {
		fmt.Fprintf(&tomlBuf, "base_url = %q\n", baseURL)
	}
	fmt.Fprintf(&tomlBuf, "wire_api = %q\n", wireAPI)
	tomlBuf.WriteString("requires_openai_auth = true\n")

	authMap := map[string]string{}
	if p.AuthMode != AuthModeOAuth && authKey != "" {
		authMap["OPENAI_API_KEY"] = authKey
	}
	authRaw, _ := json.MarshalIndent(authMap, "", "  ")
	return []byte(tomlBuf.String()), append(authRaw, '\n')
}
