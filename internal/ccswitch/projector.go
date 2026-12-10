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
// All CLI HOME / XDG / AppData / config dirs are isolated strictly inside RunDir
// (under .provena/runs/<runId>) and NEVER read or write host ~/.claude, ~/.codex, or ~/.cc-switch.
type ProjectionOptions struct {
	RunDir          string
	Profile         ResolvedProfile
	ProxyBaseURL    string // e.g. http://127.0.0.1:8080/internal/llm-proxy/<token>
	ProxyAuthSecret string // e.g. ephemeral_<token>
	PeerMCPURL      string // Optional: http://127.0.0.1:8080/internal/mcp/peer-critic/<token>
	AllowWebSearch  bool
	ProvenaHomesDir string // Isolated .provena/homes directory (for OAuth credentials inside .provena/)
}

// TransientProjection holds the isolated config root and subprocess env vars for one run.
type TransientProjection struct {
	HomeDir       string
	VirtualHome   string
	EnvVars       map[string]string
	Cleanup       func() error
}

// ProjectTransientHome materializes an isolated virtual HOME + .claude-home or .codex-home
// under opts.RunDir without touching host global ~, ~/.claude, ~/.codex, or ~/.cc-switch.
func ProjectTransientHome(opts ProjectionOptions) (TransientProjection, error) {
	if strings.TrimSpace(opts.RunDir) == "" {
		return TransientProjection{}, fmt.Errorf("run directory is required for transient projection")
	}

	// Always isolate OS HOME / USERPROFILE / XDG / AppData inside RunDir/.home so
	// child CLIs cannot write .claude.json, caches, history, or .cc-switch into host ~.
	virtualHome := filepath.Join(opts.RunDir, ".home")
	xdgConfig := filepath.Join(virtualHome, ".config")
	xdgData := filepath.Join(virtualHome, ".local", "share")
	xdgCache := filepath.Join(virtualHome, ".cache")
	appData := filepath.Join(virtualHome, "AppData", "Roaming")
	localAppData := filepath.Join(virtualHome, "AppData", "Local")
	ccSwitchHome := filepath.Join(virtualHome, ".cc-switch")
	for _, dir := range []string{virtualHome, xdgConfig, xdgData, xdgCache, appData, localAppData, ccSwitchHome} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return TransientProjection{}, err
		}
	}

	baseEnv := map[string]string{
		"HOME":            virtualHome,
		"USERPROFILE":     virtualHome,
		"XDG_CONFIG_HOME": xdgConfig,
		"XDG_DATA_HOME":   xdgData,
		"XDG_CACHE_HOME":  xdgCache,
		"APPDATA":         appData,
		"LOCALAPPDATA":    localAppData,
		"CC_SWITCH_HOME":  ccSwitchHome,
	}

	provenaHomes := strings.TrimSpace(opts.ProvenaHomesDir)

	if opts.Profile.AppType == AppClaude {
		claudeHome := filepath.Join(opts.RunDir, ".claude-home")
		if err := os.MkdirAll(claudeHome, 0o700); err != nil {
			return TransientProjection{}, err
		}
		settingsBytes := buildClaudeSettingsJSON(opts.Profile, opts.ProxyBaseURL, opts.ProxyAuthSecret, opts.PeerMCPURL, opts.AllowWebSearch)
		if err := os.WriteFile(filepath.Join(claudeHome, "settings.json"), settingsBytes, 0o600); err != nil {
			return TransientProjection{}, err
		}
		if opts.Profile.AuthMode == AuthModeOAuth && provenaHomes != "" {
			isolatedCred := filepath.Join(provenaHomes, "claude", ".credentials.json")
			if raw, err := os.ReadFile(isolatedCred); err == nil && len(raw) > 2 {
				_ = os.WriteFile(filepath.Join(claudeHome, ".credentials.json"), raw, 0o600)
			}
		}
		baseEnv["CLAUDE_CONFIG_DIR"] = claudeHome
		return TransientProjection{
			HomeDir:     claudeHome,
			VirtualHome: virtualHome,
			EnvVars:     baseEnv,
			Cleanup: func() error {
				err1 := os.RemoveAll(claudeHome)
				err2 := os.RemoveAll(virtualHome)
				if err1 != nil {
					return err1
				}
				return err2
			},
		}, nil
	}

	codexHome := filepath.Join(opts.RunDir, ".codex-home")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return TransientProjection{}, err
	}
	tomlBytes, authBytes := buildCodexFiles(opts.Profile, opts.ProxyBaseURL, opts.ProxyAuthSecret)
	if opts.Profile.AuthMode == AuthModeOAuth && provenaHomes != "" {
		isolatedAuth := filepath.Join(provenaHomes, "codex", "auth.json")
		if raw, err := os.ReadFile(isolatedAuth); err == nil && len(raw) > 2 {
			authBytes = raw
		}
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), tomlBytes, 0o600); err != nil {
		return TransientProjection{}, err
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), authBytes, 0o600); err != nil {
		return TransientProjection{}, err
	}
	baseEnv["CODEX_HOME"] = codexHome
	return TransientProjection{
		HomeDir:     codexHome,
		VirtualHome: virtualHome,
		EnvVars:     baseEnv,
		Cleanup: func() error {
			err1 := os.RemoveAll(codexHome)
			err2 := os.RemoveAll(virtualHome)
			if err1 != nil {
				return err1
			}
			return err2
		},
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
	tomlBuf.WriteString("approval_policy = \"never\"\n")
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
