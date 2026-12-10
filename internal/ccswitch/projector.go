package ccswitch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProjectRequest specifies a single-run transient CLI configuration projection.
// Real upstream API keys are NEVER written into the projected files; instead,
// CLI subprocesses receive only ProxyBaseURL + EphemeralToken.
type ProjectRequest struct {
	RunDir         string          // Isolated run directory, e.g. <data-dir>/runs/<runId>
	TargetApp      string          // AppClaude or AppCodex (determines .claude-home vs .codex-home)
	Profile        ResolvedProfile // Source provider profile from cc-switch.db
	ProxyBaseURL   string          // Required for AuthModeAPIKey: http://127.0.0.1:<port>/internal/llm-proxy/<runToken>
	EphemeralToken string          // Required for AuthModeAPIKey: ephemeral_<runToken>
	ModelOverride  string          // Optional per-role or per-task model override
	PeerMCPURL     string          // Optional in-step peer-critic Streamable HTTP MCP endpoint
	HostHomeDir    string          // Used only when AuthMode == AuthModeOfficialLogin to project OAuth login state
}

type ProjectResult struct {
	ConfigDir     string            `json:"configDir"`
	Env           map[string]string `json:"env"`
	MCPConfigPath string            `json:"mcpConfigPath,omitempty"`
	ResolvedModel string            `json:"resolvedModel"`
	AuthMode      string            `json:"authMode"`
}

// ProjectRunConfig materializes an isolated .claude-home or .codex-home inside req.RunDir
// without touching global ~/.claude or ~/.codex and without writing plaintext API keys.
func ProjectRunConfig(req ProjectRequest) (ProjectResult, error) {
	if strings.TrimSpace(req.RunDir) == "" {
		return ProjectResult{}, errors.New("transient run directory is required")
	}
	targetApp := strings.TrimSpace(req.TargetApp)
	if targetApp == "" {
		targetApp = req.Profile.AppType
	}
	if !ValidAppType(targetApp) {
		return ProjectResult{}, ErrInvalidAppType
	}
	if !req.Profile.Configured {
		return ProjectResult{}, ErrProfileNoAuth
	}
	resolvedModel := strings.TrimSpace(req.ModelOverride)
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(req.Profile.Model)
	}

	authMode := req.Profile.AuthMode
	if authMode == "" {
		authMode = AuthModeAPIKey
	}
	if authMode == AuthModeAPIKey {
		if strings.TrimSpace(req.ProxyBaseURL) == "" || strings.TrimSpace(req.EphemeralToken) == "" {
			return ProjectResult{}, errors.New("loopback proxy URL and ephemeral token are required for API-key projection")
		}
		if req.Profile.APIKey != "" && strings.Contains(req.EphemeralToken, req.Profile.APIKey) {
			return ProjectResult{}, errors.New("ephemeral token must never contain plaintext upstream API key")
		}
	}

	switch targetApp {
	case AppClaude:
		return projectClaudeHome(req, authMode, resolvedModel)
	case AppCodex:
		return projectCodexHome(req, authMode, resolvedModel)
	default:
		return ProjectResult{}, ErrInvalidAppType
	}
}

func projectClaudeHome(req ProjectRequest, authMode, resolvedModel string) (ProjectResult, error) {
	configDir := filepath.Join(req.RunDir, ".claude-home")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return ProjectResult{}, fmt.Errorf("create transient .claude-home: %w", err)
	}

	// Start from non-secret settings fields if the profile came from claude app_type,
	// stripping ALL secret-bearing environment keys before injecting ephemeral proxy pointers.
	settings := map[string]any{}
	if req.Profile.AppType == AppClaude && req.Profile.RawSettingsConfig != "" {
		_ = json.Unmarshal([]byte(req.Profile.RawSettingsConfig), &settings)
	}
	delete(settings, "apiKeyHelper")

	envOut := map[string]string{}
	if rawEnv, ok := settings["env"].(map[string]any); ok {
		for k, v := range rawEnv {
			upper := strings.ToUpper(strings.TrimSpace(k))
			if strings.Contains(upper, "KEY") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "PASSWORD") {
				continue
			}
			if strVal, ok := v.(string); ok {
				envOut[k] = strVal
			}
		}
	}

	if authMode == AuthModeOfficialLogin {
		delete(envOut, "ANTHROPIC_BASE_URL")
		delete(envOut, "ANTHROPIC_AUTH_TOKEN")
		delete(envOut, "ANTHROPIC_API_KEY")
		if resolvedModel != "" {
			envOut["ANTHROPIC_MODEL"] = resolvedModel
		}
		if err := copyOfficialClaudeCredentials(req.HostHomeDir, configDir); err != nil {
			return ProjectResult{}, err
		}
	} else {
		proxyURL := strings.TrimRight(strings.TrimSpace(req.ProxyBaseURL), "/")
		envOut["ANTHROPIC_BASE_URL"] = proxyURL
		envOut["ANTHROPIC_AUTH_TOKEN"] = req.EphemeralToken
		if resolvedModel != "" {
			envOut["ANTHROPIC_MODEL"] = resolvedModel
		}
	}
	settings["env"] = envOut

	var mcpConfigPath string
	if peerURL := strings.TrimSpace(req.PeerMCPURL); peerURL != "" {
		mcpPayload := map[string]any{
			"mcpServers": map[string]any{
				"peer_critic": map[string]any{
					"type": "http",
					"url":  peerURL,
				},
			},
		}
		mcpBytes, err := json.MarshalIndent(mcpPayload, "", "  ")
		if err != nil {
			return ProjectResult{}, err
		}
		mcpConfigPath = filepath.Join(configDir, "mcp.json")
		if err := os.WriteFile(mcpConfigPath, append(mcpBytes, '\n'), 0o600); err != nil {
			return ProjectResult{}, err
		}
	}

	settingsBytes, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return ProjectResult{}, err
	}
	if err := os.WriteFile(filepath.Join(configDir, "settings.json"), append(settingsBytes, '\n'), 0o600); err != nil {
		return ProjectResult{}, err
	}

	return ProjectResult{
		ConfigDir:     configDir,
		Env:           map[string]string{"CLAUDE_CONFIG_DIR": configDir},
		MCPConfigPath: mcpConfigPath,
		ResolvedModel: resolvedModel,
		AuthMode:      authMode,
	}, nil
}

func projectCodexHome(req ProjectRequest, authMode, resolvedModel string) (ProjectResult, error) {
	configDir := filepath.Join(req.RunDir, ".codex-home")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return ProjectResult{}, fmt.Errorf("create transient .codex-home: %w", err)
	}
	if resolvedModel == "" {
		resolvedModel = "gpt-5.2"
	}

	var tomlBuilder strings.Builder
	if strings.TrimSpace(req.PeerMCPURL) != "" {
		fmt.Fprintf(&tomlBuilder, "experimental_use_rmcp_client = true\n")
	}
	if authMode == AuthModeOfficialLogin {
		fmt.Fprintf(&tomlBuilder, "model = %s\n", quoteTOML(resolvedModel))
		if err := copyOfficialCodexCredentials(req.Profile, req.HostHomeDir, filepath.Join(configDir, "auth.json")); err != nil {
			return ProjectResult{}, err
		}
	} else {
		wireAPI := strings.TrimSpace(req.Profile.WireAPI)
		if wireAPI != "chat" && wireAPI != "responses" {
			wireAPI = "responses"
		}
		proxyV1 := strings.TrimRight(strings.TrimSpace(req.ProxyBaseURL), "/") + "/v1"
		fmt.Fprintf(&tomlBuilder, "model_provider = \"provena_proxy\"\n")
		fmt.Fprintf(&tomlBuilder, "model = %s\n\n", quoteTOML(resolvedModel))
		fmt.Fprintf(&tomlBuilder, "[model_providers.provena_proxy]\n")
		fmt.Fprintf(&tomlBuilder, "name = \"Provena Zero-Secret Loopback Proxy\"\n")
		fmt.Fprintf(&tomlBuilder, "base_url = %s\n", quoteTOML(proxyV1))
		fmt.Fprintf(&tomlBuilder, "wire_api = %s\n", quoteTOML(wireAPI))
		fmt.Fprintf(&tomlBuilder, "env_key = \"OPENAI_API_KEY\"\n")

		authBytes, err := json.MarshalIndent(map[string]string{
			"OPENAI_API_KEY": req.EphemeralToken,
		}, "", "  ")
		if err != nil {
			return ProjectResult{}, err
		}
		if err := os.WriteFile(filepath.Join(configDir, "auth.json"), append(authBytes, '\n'), 0o600); err != nil {
			return ProjectResult{}, err
		}
	}

	if peerURL := strings.TrimSpace(req.PeerMCPURL); peerURL != "" {
		fmt.Fprintf(&tomlBuilder, "\n[mcp_servers.peer_critic]\n")
		fmt.Fprintf(&tomlBuilder, "url = %s\n", quoteTOML(peerURL))
	}

	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(tomlBuilder.String()), 0o600); err != nil {
		return ProjectResult{}, err
	}

	return ProjectResult{
		ConfigDir:     configDir,
		Env:           map[string]string{"CODEX_HOME": configDir},
		ResolvedModel: resolvedModel,
		AuthMode:      authMode,
	}, nil
}

func copyOfficialClaudeCredentials(hostHome, targetConfigDir string) error {
	if strings.TrimSpace(hostHome) == "" {
		return ErrProfileNoAuth
	}
	src := filepath.Join(hostHome, ".claude", ".credentials.json")
	raw, err := os.ReadFile(src)
	if err != nil || len(strings.TrimSpace(string(raw))) <= 2 {
		return ErrProfileNoAuth
	}
	return os.WriteFile(filepath.Join(targetConfigDir, ".credentials.json"), raw, 0o600)
}

func copyOfficialCodexCredentials(profile ResolvedProfile, hostHome, targetAuthPath string) error {
	var cfg struct {
		Auth map[string]any `json:"auth"`
	}
	if profile.RawSettingsConfig != "" && json.Unmarshal([]byte(profile.RawSettingsConfig), &cfg) == nil && hasNonEmptyAuthFields(cfg.Auth) {
		raw, err := json.MarshalIndent(cfg.Auth, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(targetAuthPath, append(raw, '\n'), 0o600)
	}
	if strings.TrimSpace(hostHome) == "" {
		return ErrProfileNoAuth
	}
	for _, candidate := range []string{
		filepath.Join(hostHome, ".codex", "auth.json"),
		filepath.Join(hostHome, ".cc-switch", "codex-login-stash.json"),
	} {
		if raw, err := os.ReadFile(candidate); err == nil && len(strings.TrimSpace(string(raw))) > 2 {
			return os.WriteFile(targetAuthPath, raw, 0o600)
		}
	}
	return ErrProfileNoAuth
}
