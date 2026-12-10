package ccswitch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ErrProfileNotFound    = errors.New("未找到指定的 CC-Switch 供应商档案")
	ErrInvalidAppType     = errors.New("不支持的 CC-Switch 应用类型（仅支持 claude 或 codex）")
	ErrInvalidProfileID   = errors.New("档案编号仅允许字母、数字、连字符与下划线（1-64 字符）")
	ErrProfileNoAuth      = errors.New("所选 CC-Switch 档案尚未配置 API 密钥或官方登录态凭据")
)

var profileIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Profile is the public, secret-redacted representation of a CC-Switch provider row.
type Profile struct {
	ID            string   `json:"id"`
	AppType       string   `json:"appType"`
	Name          string   `json:"name"`
	Category      string   `json:"category,omitempty"`
	AuthMode      string   `json:"authMode"`
	BaseURL       string   `json:"baseUrl,omitempty"`
	Model         string   `json:"model,omitempty"`
	WireAPI       string   `json:"wireApi,omitempty"`
	ModelProvider string   `json:"modelProvider,omitempty"`
	HasAPIKey     bool     `json:"hasApiKey"`
	Configured    bool     `json:"configured"`
	IsCurrent     bool     `json:"isCurrent"`
	WebsiteURL    string   `json:"websiteUrl,omitempty"`
	Notes         string   `json:"notes,omitempty"`
	Endpoints     []string `json:"endpoints,omitempty"`
	CreatedAt     int64    `json:"createdAt,omitempty"`
	SortIndex     int      `json:"sortIndex,omitempty"`
}

// ResolvedProfile holds in-memory secret material solely for the Go host
// CredentialProxy or explicit user-triggered host terminal sync.
type ResolvedProfile struct {
	Profile
	APIKey            string
	RawSettingsConfig string
	RawMeta           string
}

type UpsertProfileInput struct {
	ID         string   `json:"id"`
	AppType    string   `json:"appType"`
	Name       string   `json:"name"`
	Category   string   `json:"category,omitempty"`
	AuthMode   string   `json:"authMode,omitempty"`
	BaseURL    string   `json:"baseUrl,omitempty"`
	APIKey     string   `json:"apiKey,omitempty"`
	KeepAPIKey bool     `json:"keepApiKey,omitempty"`
	Model      string   `json:"model,omitempty"`
	WireAPI    string   `json:"wireApi,omitempty"`
	WebsiteURL string   `json:"websiteUrl,omitempty"`
	Notes      string   `json:"notes,omitempty"`
	IsCurrent  *bool    `json:"isCurrent,omitempty"`
	Endpoints  []string `json:"endpoints,omitempty"`
}

func ValidAppType(appType string) bool {
	return appType == AppClaude || appType == AppCodex
}

func ValidProfileID(id string) bool {
	return profileIDPattern.MatchString(strings.TrimSpace(id))
}

func parseStoredProfile(id, appType, name, category, providerType, websiteURL, notes, rawSettings, rawMeta string, isCurrent bool, createdAt int64, sortIndex int, hostHome string) ResolvedProfile {
	p := ResolvedProfile{
		Profile: Profile{
			ID:         id,
			AppType:    appType,
			Name:       name,
			Category:   category,
			WebsiteURL: websiteURL,
			Notes:      notes,
			IsCurrent:  isCurrent,
			CreatedAt:  createdAt,
			SortIndex:  sortIndex,
			AuthMode:   AuthModeAPIKey,
		},
		RawSettingsConfig: rawSettings,
		RawMeta:           rawMeta,
	}

	switch appType {
	case AppClaude:
		parseClaudeSettings(&p, providerType, hostHome)
	case AppCodex:
		parseCodexSettings(&p, providerType, hostHome)
	}
	return p
}

func parseClaudeSettings(p *ResolvedProfile, providerType, hostHome string) {
	var cfg struct {
		Env map[string]any `json:"env"`
	}
	_ = json.Unmarshal([]byte(p.RawSettingsConfig), &cfg)
	getStr := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := cfg.Env[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	p.BaseURL = getStr("ANTHROPIC_BASE_URL")
	p.APIKey = getStr("ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY")
	p.Model = getStr("ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL")
	p.HasAPIKey = p.APIKey != ""

	if !p.HasAPIKey && (strings.EqualFold(p.Category, "official") || strings.EqualFold(providerType, "oauth")) {
		p.AuthMode = AuthModeOfficialLogin
		p.Configured = hasClaudeOfficialCredentials(hostHome)
		if p.BaseURL == "" {
			p.BaseURL = DefaultAnthropicBaseURL
		}
		return
	}
	if p.BaseURL == "" {
		p.BaseURL = DefaultAnthropicBaseURL
	}
	p.Configured = p.HasAPIKey || isLoopbackURL(p.BaseURL)
}

func parseCodexSettings(p *ResolvedProfile, providerType, hostHome string) {
	var cfg struct {
		Auth   map[string]any `json:"auth"`
		Config string         `json:"config"`
	}
	_ = json.Unmarshal([]byte(p.RawSettingsConfig), &cfg)
	for _, key := range []string{"OPENAI_API_KEY", "API_KEY", "api_key"} {
		if v, ok := cfg.Auth[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				p.APIKey = strings.TrimSpace(s)
				break
			}
		}
	}
	parsed := parseCodexTOML(cfg.Config)
	p.Model = parsed.model
	p.ModelProvider = parsed.modelProvider
	p.BaseURL = parsed.baseURL
	p.WireAPI = parsed.wireAPI
	if p.WireAPI == "" {
		p.WireAPI = "responses"
	}
	p.HasAPIKey = p.APIKey != ""

	// Official ChatGPT login may carry tokens in auth map (e.g. tokens / id_token / access_token) or host ~/.codex/auth.json.
	hasEmbeddedOAuth := len(cfg.Auth) > 0 && !p.HasAPIKey && hasNonEmptyAuthFields(cfg.Auth)
	if !p.HasAPIKey && (hasEmbeddedOAuth || strings.EqualFold(p.Category, "official") || strings.EqualFold(providerType, "oauth")) {
		p.AuthMode = AuthModeOfficialLogin
		p.Configured = hasEmbeddedOAuth || hasCodexOfficialCredentials(hostHome)
		if p.BaseURL == "" {
			p.BaseURL = DefaultOpenAIBaseURL
		}
		return
	}
	if p.BaseURL == "" {
		p.BaseURL = DefaultOpenAIBaseURL
	}
	p.Configured = p.HasAPIKey || isLoopbackURL(p.BaseURL)
}

func hasNonEmptyAuthFields(m map[string]any) bool {
	for _, v := range m {
		switch val := v.(type) {
		case string:
			if strings.TrimSpace(val) != "" {
				return true
			}
		case map[string]any:
			if len(val) > 0 {
				return true
			}
		}
	}
	return false
}

func hasClaudeOfficialCredentials(hostHome string) bool {
	if strings.TrimSpace(hostHome) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(hostHome, ".claude", ".credentials.json"))
	return err == nil && info.Mode().IsRegular() && info.Size() > 2
}

func hasCodexOfficialCredentials(hostHome string) bool {
	if strings.TrimSpace(hostHome) == "" {
		return false
	}
	for _, candidate := range []string{
		filepath.Join(hostHome, ".codex", "auth.json"),
		filepath.Join(hostHome, ".cc-switch", "codex-login-stash.json"),
	} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Size() > 2 {
			return true
		}
	}
	return false
}

func isLoopbackURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://127.0.0.1") ||
		strings.HasPrefix(lower, "http://localhost") ||
		strings.HasPrefix(lower, "http://[::1]")
}

type codexTOMLSummary struct {
	model         string
	modelProvider string
	baseURL       string
	wireAPI       string
}

func parseCodexTOML(raw string) codexTOMLSummary {
	var out codexTOMLSummary
	section := ""
	providerBase := make(map[string]string)
	providerWire := make(map[string]string)

	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(stripTOMLComment(line))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := unquoteTOMLString(strings.TrimSpace(v))
		if section == "" {
			switch key {
			case "model":
				out.model = val
			case "model_provider":
				out.modelProvider = val
			case "base_url":
				if out.baseURL == "" {
					out.baseURL = val
				}
			case "wire_api":
				if out.wireAPI == "" {
					out.wireAPI = val
				}
			}
			continue
		}
		if prov, ok := strings.CutPrefix(section, "model_providers."); ok {
			prov = strings.Trim(prov, `"' `)
			switch key {
			case "base_url":
				providerBase[prov] = val
			case "wire_api":
				providerWire[prov] = val
			}
		}
	}
	if out.modelProvider != "" {
		if u := providerBase[out.modelProvider]; u != "" {
			out.baseURL = u
		}
		if w := providerWire[out.modelProvider]; w != "" {
			out.wireAPI = w
		}
	}
	if out.baseURL == "" {
		for _, u := range providerBase {
			if u != "" {
				out.baseURL = u
				break
			}
		}
	}
	if out.wireAPI == "" {
		for _, w := range providerWire {
			if w != "" {
				out.wireAPI = w
				break
			}
		}
	}
	return out
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inDouble {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLString(v string) string {
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		if v[0] == '"' {
			var unq string
			if err := json.Unmarshal([]byte(v), &unq); err == nil {
				return unq
			}
		}
		return v[1 : len(v)-1]
	}
	return v
}

func buildSettingsConfig(input UpsertProfileInput, existing *ResolvedProfile) (string, string, error) {
	category := strings.TrimSpace(input.Category)
	authMode := strings.TrimSpace(input.AuthMode)
	if authMode == "" {
		if strings.EqualFold(category, "official") {
			authMode = AuthModeOfficialLogin
		} else if existing != nil && existing.AuthMode != "" {
			authMode = existing.AuthMode
		} else {
			authMode = AuthModeAPIKey
		}
	}
	if authMode == AuthModeOfficialLogin && category == "" {
		category = "official"
	}
	if category == "" {
		if existing != nil && existing.Category != "" {
			category = existing.Category
		} else {
			category = "custom"
		}
	}

	apiKey := strings.TrimSpace(input.APIKey)
	if apiKey == "" && input.KeepAPIKey && existing != nil {
		apiKey = existing.APIKey
	}

	switch input.AppType {
	case AppClaude:
		root := map[string]any{}
		if existing != nil && existing.RawSettingsConfig != "" {
			_ = json.Unmarshal([]byte(existing.RawSettingsConfig), &root)
		}
		if authMode == AuthModeOfficialLogin {
			root["env"] = map[string]any{}
			encoded, err := json.Marshal(root)
			return string(encoded), category, err
		}
		envMap, _ := root["env"].(map[string]any)
		if envMap == nil {
			envMap = map[string]any{}
		}
		baseURL := strings.TrimSpace(input.BaseURL)
		if baseURL == "" && existing != nil {
			baseURL = existing.BaseURL
		}
		if baseURL == "" {
			baseURL = DefaultAnthropicBaseURL
		}
		model := strings.TrimSpace(input.Model)
		if model == "" && existing != nil {
			model = existing.Model
		}
		envMap["ANTHROPIC_BASE_URL"] = baseURL
		envMap["ANTHROPIC_AUTH_TOKEN"] = apiKey
		delete(envMap, "ANTHROPIC_API_KEY")
		if model != "" {
			envMap["ANTHROPIC_MODEL"] = model
		}
		root["env"] = envMap
		encoded, err := json.Marshal(root)
		return string(encoded), category, err

	case AppCodex:
		var root map[string]any
		if existing != nil && existing.RawSettingsConfig != "" {
			_ = json.Unmarshal([]byte(existing.RawSettingsConfig), &root)
		}
		if root == nil {
			root = map[string]any{}
		}
		model := strings.TrimSpace(input.Model)
		if model == "" && existing != nil {
			model = existing.Model
		}
		if model == "" {
			model = "gpt-5.2"
		}
		if authMode == AuthModeOfficialLogin {
			if _, ok := root["auth"]; !ok {
				root["auth"] = map[string]any{}
			}
			root["config"] = fmt.Sprintf("model = %s\n", quoteTOML(model))
			encoded, err := json.Marshal(root)
			return string(encoded), category, err
		}
		baseURL := strings.TrimSpace(input.BaseURL)
		if baseURL == "" && existing != nil {
			baseURL = existing.BaseURL
		}
		if baseURL == "" {
			baseURL = DefaultOpenAIBaseURL
		}
		wireAPI := strings.TrimSpace(input.WireAPI)
		if wireAPI == "" && existing != nil {
			wireAPI = existing.WireAPI
		}
		if wireAPI != "chat" && wireAPI != "responses" {
			wireAPI = "responses"
		}
		providerKey := sanitizeTOMLIdent(input.ID)
		tomlText := fmt.Sprintf(
			"model_provider = %s\nmodel = %s\n\n[model_providers.%s]\nname = %s\nbase_url = %s\nwire_api = %s\n",
			quoteTOML(providerKey),
			quoteTOML(model),
			providerKey,
			quoteTOML(strings.TrimSpace(input.Name)),
			quoteTOML(baseURL),
			quoteTOML(wireAPI),
		)
		root["auth"] = map[string]any{"OPENAI_API_KEY": apiKey}
		root["config"] = tomlText
		encoded, err := json.Marshal(root)
		return string(encoded), category, err

	default:
		return "", "", ErrInvalidAppType
	}
}

func quoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func sanitizeTOMLIdent(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		return "provider_" + out
	}
	return out
}
