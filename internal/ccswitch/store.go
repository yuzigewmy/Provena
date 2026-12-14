// Package ccswitch provides Provena's built-in CC-Switch compatible SQLite
// provider control plane, per-task transient home projection (zero host global
// mutation), role routing, and heterogeneous adversarial review verification.
package ccswitch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	AppClaude = "claude"
	AppCodex  = "codex"

	AuthModeAPIKey = "api_key"
	AuthModeOAuth  = "oauth"

	EnvHostCCSwitchDB = "PROVENA_HOST_CCSWITCH_DB"
)

// ErrHostIsolationEnforced is returned when any operation attempts to mutate
// host ~/.cc-switch, ~/.claude, or ~/.codex directories.
var ErrHostIsolationEnforced = errors.New("Provena 内置 codex / claude / cc-switch 已强制物理隔离在 .provena/ 目录内，禁止修改宿主机配置目录")

const ccSwitchSchema = `
CREATE TABLE IF NOT EXISTS providers (
	id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	name TEXT NOT NULL,
	settings_config TEXT NOT NULL,
	website_url TEXT,
	category TEXT,
	created_at INTEGER,
	sort_index INTEGER,
	notes TEXT,
	icon TEXT,
	icon_color TEXT,
	meta TEXT NOT NULL DEFAULT '{}',
	is_current BOOLEAN NOT NULL DEFAULT 0,
	in_failover_queue BOOLEAN NOT NULL DEFAULT 0,
	cost_multiplier TEXT NOT NULL DEFAULT '1.0',
	limit_daily_usd TEXT,
	limit_monthly_usd TEXT,
	provider_type TEXT,
	PRIMARY KEY (id, app_type)
);
CREATE TABLE IF NOT EXISTS provider_endpoints (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider_id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	url TEXT NOT NULL,
	added_at INTEGER,
	FOREIGN KEY (provider_id, app_type) REFERENCES providers(id, app_type) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT
);
CREATE TABLE IF NOT EXISTS provider_health (
	provider_id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	is_healthy INTEGER NOT NULL DEFAULT 1,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	last_success_at TEXT,
	last_failure_at TEXT,
	last_error TEXT,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (provider_id, app_type),
	FOREIGN KEY (provider_id, app_type) REFERENCES providers(id, app_type) ON DELETE CASCADE
);
`

// Profile is the safe public view of a CC-Switch provider profile.
// It NEVER carries the raw API key over JSON.
type Profile struct {
	ID              string `json:"id"`
	AppType         string `json:"appType"` // "claude" | "codex"
	Name            string `json:"name"`
	Category        string `json:"category,omitempty"`
	ProviderType    string `json:"providerType,omitempty"`
	AuthMode        string `json:"authMode"` // "api_key" | "oauth"
	BaseURL         string `json:"baseUrl,omitempty"`
	Model           string `json:"model,omitempty"`
	WireAPI         string `json:"wireApi,omitempty"`
	HasAPIKey       bool   `json:"hasApiKey"`
	Configured      bool   `json:"configured"`
	IsCurrent       bool   `json:"isCurrent"`
	WebsiteURL      string `json:"websiteUrl,omitempty"`
	Notes           string `json:"notes,omitempty"`
	SortIndex       int    `json:"sortIndex"`
	Source          string `json:"source"` // "builtin-db" | "host-shared"
}

// ResolvedProfile is the internal credential-bearing profile kept strictly inside Go host memory.
type ResolvedProfile struct {
	Profile
	APIKey        string
	HasLocalLogin bool
	ExtraEnv      map[string]string
	ExtraHeaders  map[string]string
	RawConfig     string // Original TOML config string for codex profiles
}

// UpsertProfileInput creates or updates a CC-Switch provider profile.
type UpsertProfileInput struct {
	ID           string `json:"id"`
	AppType      string `json:"appType"` // "claude" | "codex"
	Name         string `json:"name"`
	Category     string `json:"category,omitempty"`
	ProviderType string `json:"providerType,omitempty"`
	AuthMode     string `json:"authMode,omitempty"` // "api_key" | "oauth"
	BaseURL      string `json:"baseUrl"`
	APIKey       string `json:"apiKey,omitempty"`
	KeepAPIKey   bool   `json:"keepApiKey,omitempty"`
	Model        string `json:"model"`
	WireAPI      string `json:"wireApi,omitempty"` // "responses" | "chat" (codex)
	WebsiteURL   string `json:"websiteUrl,omitempty"`
	Notes        string `json:"notes,omitempty"`
}

// HostDBStatus reports Provena's isolated .provena/cc-switch storage status.
// Host ~/.cc-switch sharing is permanently disabled to avoid affecting host tools.
type HostDBStatus struct {
	Isolated      bool   `json:"isolated"`
	ProvenaDir    string `json:"provenaDir"`
	HostPath      string `json:"hostPath,omitempty"`
	HostExists    bool   `json:"hostExists"`
	HostProfiles  int    `json:"hostProfiles"`
	SharedMode    bool   `json:"sharedMode"`
	ActiveDBPath  string `json:"activeDbPath"`
	LastSyncMtime string `json:"lastSyncMtime,omitempty"`
}

// Manager manages Provena's strictly isolated .provena/cc-switch/cc-switch.db
// and .provena/homes/{claude,codex,cc-switch} directories, with optional read-only
// import or read-only live sharing from host ~/.cc-switch/cc-switch.db.
type Manager struct {
	mu             sync.RWMutex
	db             *sql.DB
	provenaDir     string
	homesDir       string
	localDBPath    string
	hostDBPath     string
	sharedHostMode bool
	hostMtime      time.Time
	cachedHost     []ResolvedProfile
}

// NormalizeProvenaDir guarantees all built-in runtime/config state lives under a .provena directory.
func NormalizeProvenaDir(rootDir string) (string, error) {
	trimmed := strings.TrimSpace(rootDir)
	if trimmed == "" {
		return "", errors.New("provena root directory is required")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	if filepath.Base(abs) != ".provena" {
		abs = filepath.Join(abs, ".provena")
	}
	return abs, nil
}

// Open opens (or initializes with built-in templates) <rootDir>/.provena/cc-switch/cc-switch.db
// and pre-creates isolated .provena/homes/{claude,codex,cc-switch} directories.
func Open(rootDir string) (*Manager, error) {
	provenaDir, err := NormalizeProvenaDir(rootDir)
	if err != nil {
		return nil, err
	}
	ccDir := filepath.Join(provenaDir, "cc-switch")
	homesDir := filepath.Join(provenaDir, "homes")
	for _, dir := range []string{
		ccDir,
		filepath.Join(homesDir, "claude"),
		filepath.Join(homesDir, "codex"),
		filepath.Join(homesDir, "cc-switch"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create isolated .provena dir %s: %w", dir, err)
		}
	}
	dbPath := filepath.Join(ccDir, "cc-switch.db")
	db, err := sql.Open("sqlite", sqliteURI(dbPath, "_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)"))
	if err != nil {
		return nil, fmt.Errorf("open .provena/cc-switch/cc-switch.db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(ccSwitchSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init cc-switch schema: %w", err)
	}
	m := &Manager{
		db:          db,
		provenaDir:  provenaDir,
		homesDir:    homesDir,
		localDBPath: dbPath,
		hostDBPath:  defaultHostCCSwitchDBPath(),
	}
	if err := m.seedDefaultTemplates(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Restore persisted read-only shared host mode preference if host DB is present.
	var sharedVal string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = 'provena_shared_host_mode'`).Scan(&sharedVal); err == nil && sharedVal == "true" {
		if info, statErr := os.Stat(m.hostDBPath); statErr == nil && !info.IsDir() {
			m.sharedHostMode = true
		}
	}
	return m, nil
}

// SetHostDBPath overrides the read-only host cc-switch.db path (primarily for tests).
func (m *Manager) SetHostDBPath(path string) {
	m.mu.Lock()
	m.hostDBPath = strings.TrimSpace(path)
	m.hostMtime = time.Time{}
	m.cachedHost = nil
	m.mu.Unlock()
}

func defaultHostCCSwitchDBPath() string {
	if override := strings.TrimSpace(os.Getenv(EnvHostCCSwitchDB)); override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".cc-switch", "cc-switch.db")
}

// ProvenaDir returns the isolated .provena root directory.
func (m *Manager) ProvenaDir() string {
	if m == nil {
		return ""
	}
	return m.provenaDir
}

// HomesDir returns .provena/homes (containing isolated claude/, codex/, cc-switch/ subdirs).
func (m *Manager) HomesDir() string {
	if m == nil {
		return ""
	}
	return m.homesDir
}

// DBPath returns the isolated .provena/cc-switch/cc-switch.db path.
func (m *Manager) DBPath() string {
	if m == nil {
		return ""
	}
	return m.localDBPath
}

// Close closes the underlying SQLite handle.
func (m *Manager) Close() error {
	if m == nil || m.db == nil {
		return nil
	}
	return m.db.Close()
}

func sqliteURI(filename, options string) string {
	filename = filepath.ToSlash(filename)
	if !strings.HasPrefix(filename, "/") {
		filename = "/" + filename
	}
	return (&url.URL{Scheme: "file", Path: filename, RawQuery: options}).String()
}

func (m *Manager) seedDefaultTemplates(ctx context.Context) error {
	var count int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM providers`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	now := time.Now().Unix()
	seeds := []struct {
		input UpsertProfileInput
		sort  int
	}{
		{UpsertProfileInput{ID: "anthropic-official", AppType: AppClaude, Name: "Anthropic Official (Claude)", Category: "official", ProviderType: "anthropic", AuthMode: AuthModeAPIKey, BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", WebsiteURL: "https://console.anthropic.com", Notes: "主力科研执行与长文写作推荐档案"}, 1},
		{UpsertProfileInput{ID: "claude-oauth", AppType: AppClaude, Name: "Claude 独立订阅登录 (OAuth)", Category: "official", ProviderType: "claude_oauth", AuthMode: AuthModeOAuth, BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", Notes: "仅读取 .provena/homes/claude/.credentials.json，与宿主机 ~/.claude 完全隔离"}, 2},
		{UpsertProfileInput{ID: "glm-coding", AppType: AppClaude, Name: "智谱 GLM Coding (Anthropic 兼容)", Category: "relay", ProviderType: "glm", AuthMode: AuthModeAPIKey, BaseURL: "https://open.bigmodel.cn/api/anthropic", Model: "glm-4.7", WebsiteURL: "https://open.bigmodel.cn", Notes: "中文科研与高性价比异构审稿档案"}, 3},
		{UpsertProfileInput{ID: "minimax-coding", AppType: AppClaude, Name: "MiniMax (Anthropic 兼容)", Category: "relay", ProviderType: "minimax", AuthMode: AuthModeAPIKey, BaseURL: "https://api.minimax.chat/anthropic", Model: "MiniMax-M2", WebsiteURL: "https://platform.minimaxi.com", Notes: "Anthropic 兼容网关模板"}, 4},
		{UpsertProfileInput{ID: "kimi-coding", AppType: AppClaude, Name: "Kimi / Moonshot (Anthropic 兼容)", Category: "relay", ProviderType: "kimi", AuthMode: AuthModeAPIKey, BaseURL: "https://api.moonshot.cn/anthropic", Model: "kimi-k2-thinking", WebsiteURL: "https://platform.moonshot.cn", Notes: "长上下文综述与文献梳理模板"}, 5},
		{UpsertProfileInput{ID: "openai-official", AppType: AppCodex, Name: "OpenAI Official (Codex)", Category: "official", ProviderType: "openai", AuthMode: AuthModeAPIKey, BaseURL: "https://api.openai.com/v1", Model: "gpt-5.2", WireAPI: "responses", WebsiteURL: "https://platform.openai.com", Notes: "异构盲审与严谨数理核查推荐档案"}, 6},
		{UpsertProfileInput{ID: "codex-oauth", AppType: AppCodex, Name: "ChatGPT 独立登录 (Codex OAuth)", Category: "official", ProviderType: "chatgpt_oauth", AuthMode: AuthModeOAuth, BaseURL: "https://api.openai.com/v1", Model: "gpt-5.2", WireAPI: "responses", Notes: "仅读取 .provena/homes/codex/auth.json，与宿主机 ~/.codex 完全隔离"}, 7},
		{UpsertProfileInput{ID: "deepseek-v3", AppType: AppCodex, Name: "DeepSeek (OpenAI 兼容)", Category: "relay", ProviderType: "deepseek", AuthMode: AuthModeAPIKey, BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", WireAPI: "chat", WebsiteURL: "https://platform.deepseek.com", Notes: "高性价比红队证伪、盲审与极速选区润色模板"}, 8},
		{UpsertProfileInput{ID: "modelscope-openai", AppType: AppCodex, Name: "ModelScope 魔搭 (OpenAI 兼容)", Category: "relay", ProviderType: "modelscope", AuthMode: AuthModeAPIKey, BaseURL: "https://api-inference.modelscope.cn/v1", Model: "Qwen/Qwen2.5-VL-72B-Instruct", WireAPI: "chat", WebsiteURL: "https://modelscope.cn", Notes: "视觉复查与 PaperBanana VLM 审图推荐模板"}, 9},
	}
	for _, s := range seeds {
		cfgJSON, metaJSON, err := encodeProviderConfig(s.input, "")
		if err != nil {
			return err
		}
		if _, err := m.db.ExecContext(ctx, `INSERT OR IGNORE INTO providers
			(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, provider_type)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.input.ID, s.input.AppType, s.input.Name, cfgJSON, s.input.WebsiteURL,
			s.input.Category, now, s.sort, s.input.Notes, metaJSON, s.input.ProviderType); err != nil {
			return err
		}
	}
	return nil
}

// HostStatus reports Provena's .provena/ isolation status plus read-only detection of
// host ~/.cc-switch/cc-switch.db for optional one-click import or read-only sharing.
func (m *Manager) HostStatus(ctx context.Context) HostDBStatus {
	m.mu.RLock()
	hostPath := m.hostDBPath
	shared := m.sharedHostMode
	m.mu.RUnlock()

	st := HostDBStatus{
		Isolated:     true,
		ProvenaDir:   ".provena",
		HostPath:     hostPath,
		SharedMode:   shared,
		ActiveDBPath: ".provena/cc-switch/cc-switch.db",
	}
	if shared && hostPath != "" {
		st.ActiveDBPath = "~/.cc-switch/cc-switch.db (只读共享) + .provena/cc-switch/cc-switch.db"
	}
	if hostPath == "" {
		return st
	}
	info, err := os.Stat(hostPath)
	if err != nil || info.IsDir() {
		return st
	}
	st.HostExists = true
	st.LastSyncMtime = info.ModTime().UTC().Format(time.RFC3339)
	if items, err := readProfilesFromSQLiteReadOnly(ctx, hostPath, "host-shared-ro"); err == nil {
		st.HostProfiles = len(items)
	}
	return st
}

// SetSharedHostMode toggles read-only live sharing of host ~/.cc-switch/cc-switch.db.
// Host DB is opened strictly read-only (mode=ro & query_only=ON); all writes still go to .provena/.
func (m *Manager) SetSharedHostMode(ctx context.Context, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if enabled {
		if m.hostDBPath == "" {
			return errors.New("宿主机未配置 ~/.cc-switch/cc-switch.db 路径")
		}
		if info, err := os.Stat(m.hostDBPath); err != nil || info.IsDir() {
			return errors.New("未检测到本机 ~/.cc-switch/cc-switch.db")
		}
	}
	m.sharedHostMode = enabled
	m.hostMtime = time.Time{}
	m.cachedHost = nil
	val := "false"
	if enabled {
		val = "true"
	}
	_, err := m.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('provena_shared_host_mode', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, val)
	return err
}

// ImportFromHostDB opens host ~/.cc-switch/cc-switch.db strictly read-only (mode=ro & query_only=ON)
// and copies claude/codex provider profiles into Provena's isolated .provena/cc-switch/cc-switch.db.
func (m *Manager) ImportFromHostDB(ctx context.Context) (int, error) {
	m.mu.RLock()
	hostPath := m.hostDBPath
	m.mu.RUnlock()
	if hostPath == "" {
		return 0, errors.New("宿主机 cc-switch.db 路径为空")
	}
	if info, err := os.Stat(hostPath); err != nil || info.IsDir() {
		return 0, errors.New("未检测到本机 ~/.cc-switch/cc-switch.db")
	}
	roDB, err := sql.Open("sqlite", sqliteURI(hostPath, "mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(ON)"))
	if err != nil {
		return 0, err
	}
	defer roDB.Close()

	rows, err := roDB.QueryContext(ctx, `SELECT id, app_type, name, settings_config,
		COALESCE(website_url,''), COALESCE(category,''), COALESCE(created_at,0),
		COALESCE(sort_index,100), COALESCE(notes,''), COALESCE(meta,'{}'),
		COALESCE(is_current,0), COALESCE(provider_type,'')
		FROM providers WHERE lower(app_type) IN ('claude', 'codex')`)
	if err != nil {
		return 0, fmt.Errorf("read host cc-switch providers: %w", err)
	}
	defer rows.Close()

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	imported := 0
	for rows.Next() {
		var id, appType, name, settingsCfg, websiteURL, category, notes, meta, providerType string
		var createdAt, sortIndex int64
		var isCurrent bool
		if err := rows.Scan(&id, &appType, &name, &settingsCfg, &websiteURL, &category,
			&createdAt, &sortIndex, &notes, &meta, &isCurrent, &providerType); err != nil {
			return 0, err
		}
		appType = strings.ToLower(strings.TrimSpace(appType))
		if _, err := tx.ExecContext(ctx, `INSERT INTO providers
			(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, is_current, provider_type)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id, app_type) DO UPDATE SET
				name = excluded.name,
				settings_config = excluded.settings_config,
				website_url = excluded.website_url,
				category = excluded.category,
				notes = excluded.notes,
				meta = excluded.meta,
				is_current = excluded.is_current,
				provider_type = excluded.provider_type`,
			id, appType, name, settingsCfg, websiteURL, category, createdAt, sortIndex, notes, meta, isCurrent, providerType); err != nil {
			return 0, err
		}
		imported++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return imported, nil
}

// ListProfiles returns safe public profiles from the active DB (local or shared host with mtime hot-reload).
func (m *Manager) ListProfiles(ctx context.Context) ([]Profile, error) {
	resolved, err := m.listResolved(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, len(resolved))
	for i := range resolved {
		out[i] = resolved[i].Profile
	}
	return out, nil
}

// ResolveProfile retrieves the full internal profile (including APIKey in memory) by ID (and optional appType).
func (m *Manager) ResolveProfile(ctx context.Context, profileID string, preferAppType string) (ResolvedProfile, error) {
	profileID = strings.TrimSpace(profileID)
	preferAppType = strings.ToLower(strings.TrimSpace(preferAppType))
	if profileID == "" {
		return ResolvedProfile{}, sql.ErrNoRows
	}
	all, err := m.listResolved(ctx)
	if err != nil {
		return ResolvedProfile{}, err
	}
	// Support composite key "appType:id" as well as bare "id".
	if app, bare, hasColon := strings.Cut(profileID, ":"); hasColon && (app == AppClaude || app == AppCodex) {
		preferAppType = app
		profileID = bare
	}
	var fallback *ResolvedProfile
	for i := range all {
		p := &all[i]
		if p.ID != profileID {
			continue
		}
		if preferAppType == "" || p.AppType == preferAppType {
			return *p, nil
		}
		if fallback == nil {
			fallback = p
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return ResolvedProfile{}, sql.ErrNoRows
}

// UpsertProfile saves or updates a provider profile in Provena's built-in cc-switch.db.
func (m *Manager) UpsertProfile(ctx context.Context, input UpsertProfileInput) (Profile, error) {
	input.ID = strings.TrimSpace(input.ID)
	input.AppType = strings.ToLower(strings.TrimSpace(input.AppType))
	input.Name = strings.TrimSpace(input.Name)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	input.Model = strings.TrimSpace(input.Model)
	input.APIKey = strings.TrimSpace(input.APIKey)
	input.WireAPI = strings.ToLower(strings.TrimSpace(input.WireAPI))
	input.AuthMode = strings.ToLower(strings.TrimSpace(input.AuthMode))

	if input.AppType != AppClaude && input.AppType != AppCodex {
		return Profile{}, errors.New("appType 必须是 claude 或 codex")
	}
	if input.ID == "" {
		input.ID = slugifyID(input.Name)
	}
	if input.ID == "" || strings.ContainsAny(input.ID, " \t\r\n/\\:") {
		return Profile{}, errors.New("档案 ID 不能为空且不能包含空格或斜杠")
	}
	if input.Name == "" {
		input.Name = input.ID
	}
	if input.AuthMode == "" {
		input.AuthMode = AuthModeAPIKey
	}
	if input.AuthMode != AuthModeAPIKey && input.AuthMode != AuthModeOAuth {
		return Profile{}, errors.New("authMode 必须是 api_key 或 oauth")
	}
	if input.AppType == AppCodex && input.WireAPI == "" {
		input.WireAPI = "responses"
	}

	existingKey := ""
	if input.KeepAPIKey && input.APIKey == "" {
		if prev, err := m.ResolveProfile(ctx, input.ID, input.AppType); err == nil {
			existingKey = prev.APIKey
		}
	}
	effectiveKey := input.APIKey
	if effectiveKey == "" {
		effectiveKey = existingKey
	}

	cfgJSON, metaJSON, err := encodeProviderConfig(input, effectiveKey)
	if err != nil {
		return Profile{}, err
	}
	now := time.Now().Unix()
	if _, err := m.db.ExecContext(ctx, `INSERT INTO providers
		(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, provider_type)
		VALUES (?, ?, ?, ?, ?, ?, ?, 50, ?, ?, ?)
		ON CONFLICT(id, app_type) DO UPDATE SET
			name = excluded.name,
			settings_config = excluded.settings_config,
			website_url = excluded.website_url,
			category = excluded.category,
			notes = excluded.notes,
			meta = excluded.meta,
			provider_type = excluded.provider_type`,
		input.ID, input.AppType, input.Name, cfgJSON, input.WebsiteURL, input.Category,
		now, input.Notes, metaJSON, input.ProviderType); err != nil {
		return Profile{}, err
	}
	resolved, err := m.ResolveProfile(ctx, input.ID, input.AppType)
	if err != nil {
		return Profile{}, err
	}
	return resolved.Profile, nil
}

// DeleteProfile deletes a provider profile from Provena's built-in cc-switch.db.
func (m *Manager) DeleteProfile(ctx context.Context, appType, id string) error {
	appType = strings.ToLower(strings.TrimSpace(appType))
	id = strings.TrimSpace(id)
	res, err := m.db.ExecContext(ctx, `DELETE FROM providers WHERE id = ? AND app_type = ?`, id, appType)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ActivateIsolatedDefault writes the chosen profile strictly inside Provena's isolated
// .provena/homes/{claude,codex} directory and marks it active in .provena/cc-switch/cc-switch.db.
// It NEVER touches host ~/.claude, ~/.codex, or ~/.cc-switch.
func (m *Manager) ActivateIsolatedDefault(ctx context.Context, appType, profileID string) error {
	profile, err := m.ResolveProfile(ctx, profileID, appType)
	if err != nil {
		return err
	}
	if profile.AppType == AppClaude {
		dir := filepath.Join(m.homesDir, "claude")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		content := buildClaudeSettingsJSON(profile, "", "", "", false)
		if err := atomicWriteFile(filepath.Join(dir, "settings.json"), content, 0o600); err != nil {
			return err
		}
	} else {
		dir := filepath.Join(m.homesDir, "codex")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		tomlBody, authBody := buildCodexFiles(profile, "", "")
		if err := atomicWriteFile(filepath.Join(dir, "config.toml"), tomlBody, 0o600); err != nil {
			return err
		}
		if err := atomicWriteFile(filepath.Join(dir, "auth.json"), authBody, 0o600); err != nil {
			return err
		}
	}
	_, _ = m.db.ExecContext(ctx, `UPDATE providers SET is_current = CASE WHEN id = ? THEN 1 ELSE 0 END WHERE app_type = ?`,
		profile.ID, profile.AppType)
	return nil
}

// ActivateHostDefault is permanently blocked to ensure Provena never modifies host CLI configs.
func (m *Manager) ActivateHostDefault(_ context.Context, _, _ string) error {
	return ErrHostIsolationEnforced
}

// HasIsolatedOAuthCred checks whether an isolated OAuth credential file with non-trivial
// login state exists strictly inside .provena/homes/{claude,codex}.
func (m *Manager) HasIsolatedOAuthCred(appType string) bool {
	if m == nil || m.homesDir == "" {
		return false
	}
	var credPath string
	if strings.ToLower(strings.TrimSpace(appType)) == AppCodex {
		credPath = filepath.Join(m.homesDir, "codex", "auth.json")
	} else {
		credPath = filepath.Join(m.homesDir, "claude", ".credentials.json")
	}
	info, err := os.Stat(credPath)
	if err != nil || info.IsDir() || info.Size() <= 2 || info.Size() > 1<<20 {
		return false
	}
	raw, err := os.ReadFile(credPath)
	if err != nil {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) <= 2 {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return true
	}
	if len(obj) == 0 {
		return false
	}
	if strings.ToLower(strings.TrimSpace(appType)) == AppCodex && len(obj) == 1 {
		if _, onlyAPIKey := obj["OPENAI_API_KEY"]; onlyAPIKey {
			return false
		}
	}
	return true
}

func (m *Manager) attachLoginState(items []ResolvedProfile) []ResolvedProfile {
	claudeLogged := m.HasIsolatedOAuthCred(AppClaude)
	codexLogged := m.HasIsolatedOAuthCred(AppCodex)
	for i := range items {
		if items[i].AuthMode == AuthModeOAuth {
			if items[i].AppType == AppCodex {
				items[i].HasLocalLogin = codexLogged
			} else {
				items[i].HasLocalLogin = claudeLogged
			}
		}
	}
	return items
}

func (m *Manager) listResolved(ctx context.Context) ([]ResolvedProfile, error) {
	localItems, err := readProfilesFromDB(ctx, m.db, "provena-isolated-db")
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	shared := m.sharedHostMode
	hostPath := m.hostDBPath
	lastMtime := m.hostMtime
	cached := m.cachedHost
	m.mu.RUnlock()

	if !shared || hostPath == "" {
		return m.attachLoginState(localItems), nil
	}

	var hostItems []ResolvedProfile
	if info, statErr := os.Stat(hostPath); statErr == nil && !info.IsDir() {
		if !info.ModTime().Equal(lastMtime) || cached == nil {
			if items, readErr := readProfilesFromSQLiteReadOnly(ctx, hostPath, "host-shared-ro"); readErr == nil {
				m.mu.Lock()
				m.hostMtime = info.ModTime()
				m.cachedHost = items
				m.mu.Unlock()
				hostItems = cloneResolved(items)
			}
		} else {
			hostItems = cloneResolved(cached)
		}
	}
	if len(hostItems) == 0 {
		return m.attachLoginState(localItems), nil
	}
	// Present read-only host profiles first, followed by any non-colliding profiles from .provena/cc-switch/cc-switch.db.
	seen := make(map[string]struct{}, len(hostItems))
	merged := make([]ResolvedProfile, 0, len(hostItems)+len(localItems))
	for _, h := range hostItems {
		seen[h.AppType+":"+h.ID] = struct{}{}
		merged = append(merged, h)
	}
	for _, loc := range localItems {
		if _, dup := seen[loc.AppType+":"+loc.ID]; !dup {
			merged = append(merged, loc)
		}
	}
	return m.attachLoginState(merged), nil
}

func cloneResolved(in []ResolvedProfile) []ResolvedProfile {
	out := make([]ResolvedProfile, len(in))
	copy(out, in)
	return out
}

func readProfilesFromSQLiteReadOnly(ctx context.Context, dbPath, source string) ([]ResolvedProfile, error) {
	roDB, err := sql.Open("sqlite", sqliteURI(dbPath, "mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(ON)"))
	if err != nil {
		return nil, err
	}
	defer roDB.Close()
	return readProfilesFromDB(ctx, roDB, source)
}

func readProfilesFromDB(ctx context.Context, db *sql.DB, source string) ([]ResolvedProfile, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, app_type, name, settings_config,
		COALESCE(website_url,''), COALESCE(category,''), COALESCE(sort_index,0),
		COALESCE(notes,''), COALESCE(meta,'{}'), COALESCE(is_current,0), COALESCE(provider_type,'')
		FROM providers
		WHERE lower(app_type) IN ('claude', 'codex')
		ORDER BY COALESCE(sort_index, 999) ASC, app_type ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ResolvedProfile
	for rows.Next() {
		var id, appType, name, settingsCfg, websiteURL, category, notes, meta, providerType string
		var sortIndex int
		var isCurrent bool
		if err := rows.Scan(&id, &appType, &name, &settingsCfg, &websiteURL, &category,
			&sortIndex, &notes, &meta, &isCurrent, &providerType); err != nil {
			return nil, err
		}
		parsed := parseProviderRow(id, strings.ToLower(strings.TrimSpace(appType)), name, settingsCfg, websiteURL, category, sortIndex, notes, meta, isCurrent, providerType, source)
		out = append(out, parsed)
	}
	return out, rows.Err()
}

var (
	tomlModelRe       = regexp.MustCompile(`(?m)^\s*model\s*=\s*"([^"]+)"`)
	tomlBaseURLRe     = regexp.MustCompile(`(?m)^\s*base_url\s*=\s*"([^"]+)"`)
	tomlWireAPIRe     = regexp.MustCompile(`(?m)^\s*wire_api\s*=\s*"([^"]+)"`)
	tomlHTTPHeadersRe = regexp.MustCompile(`(?m)^\s*http_headers\s*=\s*\{([^}]*)\}`)
	tomlKVRe          = regexp.MustCompile(`"([^"]+)"\s*=\s*"([^"]*)"`)
	slugCleanRe       = regexp.MustCompile(`[^a-z0-9_-]+`)
)

func parseProviderRow(id, appType, name, settingsCfg, websiteURL, category string, sortIndex int, notes, meta string, isCurrent bool, providerType, source string) ResolvedProfile {
	res := ResolvedProfile{
		Profile: Profile{
			ID:           id,
			AppType:      appType,
			Name:         name,
			Category:     category,
			ProviderType: providerType,
			AuthMode:     AuthModeAPIKey,
			WebsiteURL:   websiteURL,
			Notes:        notes,
			SortIndex:    sortIndex,
			IsCurrent:    isCurrent,
			Source:       source,
		},
		ExtraEnv:     map[string]string{},
		ExtraHeaders: map[string]string{},
	}

	var metaObj map[string]any
	if err := json.Unmarshal([]byte(meta), &metaObj); err == nil {
		if am, ok := metaObj["authMode"].(string); ok && (am == AuthModeOAuth || am == AuthModeAPIKey) {
			res.AuthMode = am
		}
	}
	if strings.Contains(strings.ToLower(providerType), "oauth") || strings.Contains(strings.ToLower(id), "oauth") {
		res.AuthMode = AuthModeOAuth
	}

	var cfg map[string]any
	if err := json.Unmarshal([]byte(settingsCfg), &cfg); err == nil {
		if appType == AppClaude {
			if envMap, ok := cfg["env"].(map[string]any); ok {
				for k, v := range envMap {
					strVal := fmt.Sprint(v)
					if strVal == "<nil>" {
						continue
					}
					switch k {
					case "ANTHROPIC_BASE_URL":
						res.BaseURL = strings.TrimSpace(strVal)
					case "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY":
						if res.APIKey == "" {
							res.APIKey = strings.TrimSpace(strVal)
						}
					case "ANTHROPIC_MODEL":
						res.Model = strings.TrimSpace(strVal)
					case "ANTHROPIC_DEFAULT_SONNET_MODEL":
						if res.Model == "" {
							res.Model = strings.TrimSpace(strVal)
						}
						res.ExtraEnv[k] = strings.TrimSpace(strVal)
					default:
						res.ExtraEnv[k] = strings.TrimSpace(strVal)
					}
				}
			}
		} else if appType == AppCodex {
			if authMap, ok := cfg["auth"].(map[string]any); ok {
				if key, ok := authMap["OPENAI_API_KEY"].(string); ok {
					res.APIKey = strings.TrimSpace(key)
				}
			}
			if rawTOML, ok := cfg["config"].(string); ok {
				res.RawConfig = rawTOML
				if m := tomlModelRe.FindStringSubmatch(rawTOML); len(m) > 1 {
					res.Model = strings.TrimSpace(m[1])
				}
				if m := tomlBaseURLRe.FindStringSubmatch(rawTOML); len(m) > 1 {
					res.BaseURL = strings.TrimSpace(m[1])
				}
				if m := tomlWireAPIRe.FindStringSubmatch(rawTOML); len(m) > 1 {
					res.WireAPI = strings.TrimSpace(m[1])
				}
				if hm := tomlHTTPHeadersRe.FindStringSubmatch(rawTOML); len(hm) > 1 {
					for _, kv := range tomlKVRe.FindAllStringSubmatch(hm[1], -1) {
						if len(kv) == 3 && strings.TrimSpace(kv[1]) != "" {
							res.ExtraHeaders[strings.TrimSpace(kv[1])] = kv[2]
						}
					}
				}
			}
		}
	}

	res.HasAPIKey = res.APIKey != ""
	if res.AuthMode == AuthModeOAuth {
		res.Configured = true
	} else {
		res.Configured = res.HasAPIKey && (res.BaseURL != "" || res.Model != "")
	}
	return res
}

func encodeProviderConfig(input UpsertProfileInput, apiKey string) (cfgJSON string, metaJSON string, err error) {
	metaBytes, err := json.Marshal(map[string]string{
		"authMode": input.AuthMode,
	})
	if err != nil {
		return "", "", err
	}
	if input.AppType == AppClaude {
		env := map[string]string{}
		if input.BaseURL != "" {
			env["ANTHROPIC_BASE_URL"] = input.BaseURL
		}
		if apiKey != "" && input.AuthMode != AuthModeOAuth {
			env["ANTHROPIC_AUTH_TOKEN"] = apiKey
		}
		if input.Model != "" {
			env["ANTHROPIC_MODEL"] = input.Model
			env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = input.Model
		}
		raw, err := json.Marshal(map[string]any{"env": env})
		return string(raw), string(metaBytes), err
	}

	// Codex format matching real cc-switch.db: {"auth":{"OPENAI_API_KEY":...},"config":"...toml..."}
	auth := map[string]string{}
	if apiKey != "" && input.AuthMode != AuthModeOAuth {
		auth["OPENAI_API_KEY"] = apiKey
	}
	wireAPI := input.WireAPI
	if wireAPI == "" {
		wireAPI = "responses"
	}
	providerKey := slugifyID(input.ID)
	if providerKey == "" {
		providerKey = "custom"
	}
	var tomlBuf strings.Builder
	fmt.Fprintf(&tomlBuf, "model_provider = %q\n", providerKey)
	if input.Model != "" {
		fmt.Fprintf(&tomlBuf, "model = %q\n", input.Model)
	}
	fmt.Fprintf(&tomlBuf, "\n[model_providers.%s]\n", providerKey)
	fmt.Fprintf(&tomlBuf, "name = %q\n", input.Name)
	if input.BaseURL != "" {
		fmt.Fprintf(&tomlBuf, "base_url = %q\n", input.BaseURL)
	}
	fmt.Fprintf(&tomlBuf, "wire_api = %q\n", wireAPI)
	tomlBuf.WriteString("requires_openai_auth = true\n")

	raw, err := json.Marshal(map[string]any{
		"auth":   auth,
		"config": tomlBuf.String(),
	})
	return string(raw), string(metaBytes), err
}

func slugifyID(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	cleaned := slugCleanRe.ReplaceAllString(lower, "-")
	return strings.Trim(cleaned, "-")
}

func atomicWriteFile(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ccswitch-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}
