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
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	DefaultDatabaseFilename = "cc-switch.db"
	settingHostSyncMode     = "provena.host_sync_mode"
	modeBundled             = "bundled"
	modeSharedHost          = "shared_host"
	LegacyEnvProfileID      = "legacy-env-default"
)

type Config struct {
	BundledDBPath string // Required: e.g. <data-dir>/cc-switch/cc-switch.db
	HostHomeDir   string // Optional: defaults to os.UserHomeDir(); injectable for hermetic tests
	HostDBPath    string // Optional: defaults to <HostHomeDir>/.cc-switch/cc-switch.db
}

type StatusReport struct {
	ActiveMode          string    `json:"activeMode"` // "bundled" | "shared_host"
	BundledDBPath       string    `json:"bundledDbPath"`
	HostDBDetected      bool      `json:"hostDbDetected"`
	HostDBPath          string    `json:"hostDbPath,omitempty"`
	TotalProfiles       int       `json:"totalProfiles"`
	ConfiguredProfiles  int       `json:"configuredProfiles"`
	ClaudeProfileCount  int       `json:"claudeProfileCount"`
	CodexProfileCount   int       `json:"codexProfileCount"`
	LastModifiedRFC3339 string    `json:"lastModified,omitempty"`
}

type ImportResult struct {
	ImportedCount int       `json:"importedCount"`
	UpdatedCount  int       `json:"updatedCount"`
	Profiles      []Profile `json:"profiles"`
}

type HostActivationReceipt struct {
	AppType      string   `json:"appType"`
	ProfileID    string   `json:"profileId"`
	WrittenFiles []string `json:"writtenFiles"`
	BackupSaved  bool     `json:"backupSaved"`
}

type Manager struct {
	bundledPath string
	hostHome    string
	hostDBPath  string
	bundledDB   *sql.DB

	mu          sync.RWMutex
	activeMode  string
	cachedMtime time.Time
	cachedPath  string
	cache       []ResolvedProfile
}

func Open(cfg Config) (*Manager, error) {
	if strings.TrimSpace(cfg.BundledDBPath) == "" {
		return nil, errors.New("bundled cc-switch database path is required")
	}
	absBundled, err := filepath.Abs(cfg.BundledDBPath)
	if err != nil {
		return nil, fmt.Errorf("resolve cc-switch database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absBundled), 0o700); err != nil {
		return nil, fmt.Errorf("create cc-switch directory: %w", err)
	}
	hostHome := strings.TrimSpace(cfg.HostHomeDir)
	if hostHome == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil {
			hostHome = home
		}
	}
	hostDBPath := strings.TrimSpace(cfg.HostDBPath)
	if hostDBPath == "" && hostHome != "" {
		hostDBPath = filepath.Join(hostHome, ".cc-switch", DefaultDatabaseFilename)
	}

	db, err := sql.Open("sqlite", sqliteURI(absBundled, "_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"))
	if err != nil {
		return nil, fmt.Errorf("open bundled cc-switch db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := initBundledSchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize cc-switch schema: %w", err)
	}

	mgr := &Manager{
		bundledPath: absBundled,
		hostHome:    hostHome,
		hostDBPath:  hostDBPath,
		bundledDB:   db,
		activeMode:  modeBundled,
	}
	var savedMode string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, settingHostSyncMode).Scan(&savedMode); err == nil {
		if savedMode == modeSharedHost && mgr.hostDBExists() {
			mgr.activeMode = modeSharedHost
		}
	}
	if _, err := mgr.reloadIfNeeded(context.Background(), true); err != nil {
		_ = db.Close()
		return nil, err
	}
	return mgr, nil
}

func (m *Manager) Close() error {
	if m == nil || m.bundledDB == nil {
		return nil
	}
	return m.bundledDB.Close()
}

func (m *Manager) HostHomeDir() string {
	if m == nil {
		return ""
	}
	return m.hostHome
}

func (m *Manager) hostDBExists() bool {
	if m == nil || strings.TrimSpace(m.hostDBPath) == "" {
		return false
	}
	info, err := os.Stat(m.hostDBPath)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func initBundledSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, schemaDDL); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM providers`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		now := time.Now().Unix()
		for _, tpl := range defaultStarterTemplates {
			isCurrent := tpl.sortIndex == 10
			if _, err := tx.ExecContext(ctx, `INSERT INTO providers
				(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, is_current)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?)`,
				tpl.id, tpl.appType, tpl.name, tpl.settingsConfig, tpl.websiteURL, tpl.category, now, tpl.sortIndex, tpl.notes, isCurrent); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (m *Manager) activeDBPathLocked() string {
	if m.activeMode == modeSharedHost && m.hostDBExists() {
		return m.hostDBPath
	}
	return m.bundledPath
}

func fileMtimeWithWAL(dbPath string) time.Time {
	var latest time.Time
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(dbPath + suffix); err == nil {
			if info.ModTime().After(latest) {
				latest = info.ModTime()
			}
		}
	}
	return latest
}

func (m *Manager) reloadIfNeeded(ctx context.Context, force bool) ([]ResolvedProfile, error) {
	m.mu.RLock()
	activePath := m.activeDBPathLocked()
	mtime := fileMtimeWithWAL(activePath)
	if !force && m.cache != nil && m.cachedPath == activePath && !mtime.After(m.cachedMtime) {
		snapshot := slices.Clone(m.cache)
		m.mu.RUnlock()
		return snapshot, nil
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	activePath = m.activeDBPathLocked()
	mtime = fileMtimeWithWAL(activePath)
	if !force && m.cache != nil && m.cachedPath == activePath && !mtime.After(m.cachedMtime) {
		return slices.Clone(m.cache), nil
	}

	var loaded []ResolvedProfile
	var err error
	if activePath == m.bundledPath {
		loaded, err = loadProfilesFromDB(ctx, m.bundledDB, m.hostHome)
	} else {
		roDB, openErr := sql.Open("sqlite", sqliteURI(activePath, "mode=ro&_pragma=busy_timeout(3000)&_pragma=trusted_schema(OFF)"))
		if openErr != nil {
			return nil, fmt.Errorf("open host cc-switch db: %w", openErr)
		}
		roDB.SetMaxOpenConns(1)
		loaded, err = loadProfilesFromDB(ctx, roDB, m.hostHome)
		_ = roDB.Close()
	}
	if err != nil {
		return nil, err
	}
	m.cache = loaded
	m.cachedPath = activePath
	m.cachedMtime = mtime
	return slices.Clone(m.cache), nil
}

func loadProfilesFromDB(ctx context.Context, db *sql.DB, hostHome string) ([]ResolvedProfile, error) {
	endpoints := make(map[string][]string)
	if epRows, epErr := db.QueryContext(ctx, `SELECT provider_id, app_type, url FROM provider_endpoints ORDER BY id ASC`); epErr == nil {
		for epRows.Next() {
			var pid, app, u string
			if err := epRows.Scan(&pid, &app, &u); err == nil && strings.TrimSpace(u) != "" {
				key := app + ":" + pid
				endpoints[key] = append(endpoints[key], strings.TrimSpace(u))
			}
		}
		_ = epRows.Close()
	}

	rows, err := db.QueryContext(ctx, `SELECT
		id, app_type, name, settings_config,
		COALESCE(website_url, ''), COALESCE(category, ''),
		COALESCE(created_at, 0), COALESCE(sort_index, 0),
		COALESCE(notes, ''), COALESCE(meta, '{}'),
		COALESCE(is_current, 0), COALESCE(provider_type, '')
		FROM providers
		WHERE app_type IN ('claude', 'codex')
		ORDER BY app_type ASC, COALESCE(sort_index, 999) ASC, COALESCE(created_at, 0) ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]ResolvedProfile, 0, 16)
	for rows.Next() {
		var (
			id, appType, name, settingsConfig string
			websiteURL, category, notes, meta string
			providerType                      string
			createdAt                         int64
			sortIndex                         int
			isCurrent                         bool
		)
		if err := rows.Scan(&id, &appType, &name, &settingsConfig, &websiteURL, &category,
			&createdAt, &sortIndex, &notes, &meta, &isCurrent, &providerType); err != nil {
			return nil, err
		}
		parsed := parseStoredProfile(id, appType, name, category, providerType, websiteURL, notes, settingsConfig, meta, isCurrent, createdAt, sortIndex, hostHome)
		parsed.Endpoints = endpoints[appType+":"+id]
		items = append(items, parsed)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (m *Manager) Status(ctx context.Context) (StatusReport, error) {
	items, err := m.reloadIfNeeded(ctx, false)
	if err != nil {
		return StatusReport{}, err
	}
	m.mu.RLock()
	activeMode := m.activeMode
	activePath := m.activeDBPathLocked()
	mtime := m.cachedMtime
	m.mu.RUnlock()

	if activeMode == modeSharedHost && !m.hostDBExists() {
		activeMode = modeBundled
	}
	report := StatusReport{
		ActiveMode:     activeMode,
		BundledDBPath:  m.bundledPath,
		HostDBDetected: m.hostDBExists(),
		TotalProfiles:  len(items),
	}
	if report.HostDBDetected {
		report.HostDBPath = m.hostDBPath
	}
	if !mtime.IsZero() && activePath != "" {
		report.LastModifiedRFC3339 = mtime.UTC().Format(time.RFC3339)
	}
	for _, item := range items {
		if item.Configured {
			report.ConfiguredProfiles++
		}
		switch item.AppType {
		case AppClaude:
			report.ClaudeProfileCount++
		case AppCodex:
			report.CodexProfileCount++
		}
	}
	return report, nil
}

func (m *Manager) ListProfiles(ctx context.Context, appType string) ([]Profile, error) {
	appType = strings.TrimSpace(appType)
	if appType != "" && !ValidAppType(appType) {
		return nil, ErrInvalidAppType
	}
	items, err := m.reloadIfNeeded(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, 0, len(items))
	for _, item := range items {
		if appType != "" && item.AppType != appType {
			continue
		}
		pub := item.Profile
		pub.Endpoints = slices.Clone(item.Endpoints)
		out = append(out, pub)
	}
	return out, nil
}

func (m *Manager) ResolveCredentials(ctx context.Context, appType, profileID string) (ResolvedProfile, error) {
	items, err := m.reloadIfNeeded(ctx, false)
	if err != nil {
		return ResolvedProfile{}, err
	}
	profileID = strings.TrimSpace(profileID)
	appType = strings.TrimSpace(appType)
	for _, item := range items {
		if (appType == "" || item.AppType == appType) && item.ID == profileID {
			return item, nil
		}
	}
	// Fallback to current profile for requested appType when profileID is empty.
	if profileID == "" && appType != "" {
		for _, item := range items {
			if item.AppType == appType && item.IsCurrent && item.Configured {
				return item, nil
			}
		}
		for _, item := range items {
			if item.AppType == appType && item.Configured {
				return item, nil
			}
		}
	}
	return ResolvedProfile{}, ErrProfileNotFound
}

func (m *Manager) SetUseHostDB(ctx context.Context, share bool) (StatusReport, error) {
	mode := modeBundled
	if share {
		if !m.hostDBExists() {
			return StatusReport{}, errors.New("未检测到宿主机 ~/.cc-switch/cc-switch.db")
		}
		mode = modeSharedHost
	}
	if _, err := m.bundledDB.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, settingHostSyncMode, mode); err != nil {
		return StatusReport{}, err
	}
	m.mu.Lock()
	m.activeMode = mode
	m.cache = nil
	m.mu.Unlock()
	return m.Status(ctx)
}

func (m *Manager) UpsertProfile(ctx context.Context, input UpsertProfileInput) (Profile, error) {
	input.ID = strings.TrimSpace(input.ID)
	input.AppType = strings.TrimSpace(input.AppType)
	input.Name = strings.TrimSpace(input.Name)
	if !ValidAppType(input.AppType) {
		return Profile{}, ErrInvalidAppType
	}
	if !ValidProfileID(input.ID) {
		return Profile{}, ErrInvalidProfileID
	}
	if input.Name == "" {
		return Profile{}, errors.New("请填写供应商档案名称")
	}
	if strings.ContainsAny(input.BaseURL+input.APIKey+input.Model, "\r\n\x00") {
		return Profile{}, errors.New("档案配置项不能包含控制字符或换行符")
	}

	m.mu.RLock()
	inSharedHost := m.activeMode == modeSharedHost && m.hostDBExists()
	m.mu.RUnlock()
	if inSharedHost {
		return Profile{}, errors.New("当前处于共享宿主机只读数据库模式，请先切换为内建数据库模式后再编辑档案")
	}

	var existingPtr *ResolvedProfile
	if existing, err := m.ResolveCredentials(ctx, input.AppType, input.ID); err == nil {
		existingPtr = &existing
	}
	settingsJSON, category, err := buildSettingsConfig(input, existingPtr)
	if err != nil {
		return Profile{}, err
	}

	tx, err := m.bundledDB.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	isCurrent := false
	if existingPtr != nil {
		isCurrent = existingPtr.IsCurrent
	}
	if input.IsCurrent != nil {
		isCurrent = *input.IsCurrent
	}
	if isCurrent {
		if _, err := tx.ExecContext(ctx, `UPDATE providers SET is_current = 0 WHERE app_type = ?`, input.AppType); err != nil {
			return Profile{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO providers
		(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, is_current)
		VALUES (?, ?, ?, ?, ?, ?, ?, 50, ?, '{}', ?)
		ON CONFLICT(id, app_type) DO UPDATE SET
			name = excluded.name,
			settings_config = excluded.settings_config,
			website_url = excluded.website_url,
			category = excluded.category,
			notes = excluded.notes,
			is_current = excluded.is_current`,
		input.ID, input.AppType, input.Name, settingsJSON,
		strings.TrimSpace(input.WebsiteURL), category, now, strings.TrimSpace(input.Notes), isCurrent); err != nil {
		return Profile{}, err
	}
	if input.Endpoints != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM provider_endpoints WHERE provider_id = ? AND app_type = ?`, input.ID, input.AppType); err != nil {
			return Profile{}, err
		}
		for _, ep := range input.Endpoints {
			ep = strings.TrimSpace(ep)
			if ep == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_endpoints (provider_id, app_type, url, added_at) VALUES (?, ?, ?, ?)`,
				input.ID, input.AppType, ep, now); err != nil {
				return Profile{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}

	if _, err := m.reloadIfNeeded(ctx, true); err != nil {
		return Profile{}, err
	}
	resolved, err := m.ResolveCredentials(ctx, input.AppType, input.ID)
	if err != nil {
		return Profile{}, err
	}
	return resolved.Profile, nil
}

func (m *Manager) DeleteProfile(ctx context.Context, appType, profileID string) error {
	appType = strings.TrimSpace(appType)
	profileID = strings.TrimSpace(profileID)
	if !ValidAppType(appType) {
		return ErrInvalidAppType
	}
	if !ValidProfileID(profileID) {
		return ErrInvalidProfileID
	}
	res, err := m.bundledDB.ExecContext(ctx, `DELETE FROM providers WHERE id = ? AND app_type = ?`, profileID, appType)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrProfileNotFound
	}
	_, err = m.reloadIfNeeded(ctx, true)
	return err
}

// UpsertLegacyEnvProfile synthesizes a non-destructive compatibility profile in bundled
// cc-switch.db when legacy RESEARCH_MODEL_* environment variables are present.
func (m *Manager) UpsertLegacyEnvProfile(ctx context.Context, baseURL, apiKey, model string) error {
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	if baseURL == "" || model == "" {
		return nil
	}
	current := true
	_, err := m.UpsertProfile(ctx, UpsertProfileInput{
		ID:        LegacyEnvProfileID,
		AppType:   AppCodex,
		Name:      "启动脚本默认模型 (" + model + ")",
		Category:  "legacy_env",
		AuthMode:  AuthModeAPIKey,
		BaseURL:   baseURL,
		APIKey:    strings.TrimSpace(apiKey),
		Model:     model,
		WireAPI:   "chat",
		Notes:     "由 RESEARCH_MODEL_* 环境变量自动同步的兼容档案",
		IsCurrent: &current,
	})
	return err
}

// ImportHostProfiles copies claude & codex provider profiles from host ~/.cc-switch/cc-switch.db
// into bundled data/cc-switch/cc-switch.db in strictly read-only mode without modifying host files.
func (m *Manager) ImportHostProfiles(ctx context.Context) (ImportResult, error) {
	if !m.hostDBExists() {
		return ImportResult{}, errors.New("未检测到宿主机 ~/.cc-switch/cc-switch.db")
	}
	hostDB, err := sql.Open("sqlite", sqliteURI(m.hostDBPath, "mode=ro&_pragma=busy_timeout(3000)&_pragma=trusted_schema(OFF)"))
	if err != nil {
		return ImportResult{}, fmt.Errorf("open host cc-switch db: %w", err)
	}
	defer hostDB.Close()
	hostDB.SetMaxOpenConns(1)

	hostProfiles, err := loadProfilesFromDB(ctx, hostDB, m.hostHome)
	if err != nil {
		return ImportResult{}, fmt.Errorf("read host cc-switch profiles: %w", err)
	}

	tx, err := m.bundledDB.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, err
	}
	defer tx.Rollback()

	var result ImportResult
	now := time.Now().Unix()
	for _, hp := range hostProfiles {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM providers WHERE id = ? AND app_type = ?)`, hp.ID, hp.AppType).Scan(&exists); err != nil {
			return ImportResult{}, err
		}
		if exists {
			result.UpdatedCount++
		} else {
			result.ImportedCount++
		}
		if hp.IsCurrent {
			if _, err := tx.ExecContext(ctx, `UPDATE providers SET is_current = 0 WHERE app_type = ?`, hp.AppType); err != nil {
				return ImportResult{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO providers
			(id, app_type, name, settings_config, website_url, category, created_at, sort_index, notes, meta, is_current)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id, app_type) DO UPDATE SET
				name = excluded.name,
				settings_config = excluded.settings_config,
				website_url = excluded.website_url,
				category = excluded.category,
				notes = excluded.notes,
				meta = excluded.meta,
				is_current = excluded.is_current`,
			hp.ID, hp.AppType, hp.Name, hp.RawSettingsConfig, hp.WebsiteURL, hp.Category,
			max(hp.CreatedAt, now), hp.SortIndex, hp.Notes, hp.RawMeta, hp.IsCurrent); err != nil {
			return ImportResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM provider_endpoints WHERE provider_id = ? AND app_type = ?`, hp.ID, hp.AppType); err != nil {
			return ImportResult{}, err
		}
		for _, ep := range hp.Endpoints {
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_endpoints (provider_id, app_type, url, added_at) VALUES (?, ?, ?, ?)`,
				hp.ID, hp.AppType, ep, now); err != nil {
				return ImportResult{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return ImportResult{}, err
	}

	profiles, err := m.ListProfiles(ctx, "")
	if err != nil {
		return ImportResult{}, err
	}
	result.Profiles = profiles
	return result, nil
}

// ActivateHostDefault writes the chosen profile to the user's global ~/.claude or ~/.codex
// ONLY when explicitly requested via POST /api/v1/ccswitch/activate-host or CLI subcommand.
// Background task execution never calls this method.
func (m *Manager) ActivateHostDefault(ctx context.Context, appType, profileID string) (HostActivationReceipt, error) {
	if strings.TrimSpace(m.hostHome) == "" {
		return HostActivationReceipt{}, errors.New("无法解析宿主机用户主目录")
	}
	profile, err := m.ResolveCredentials(ctx, appType, profileID)
	if err != nil {
		return HostActivationReceipt{}, err
	}
	if !profile.Configured {
		return HostActivationReceipt{}, ErrProfileNoAuth
	}

	receipt := HostActivationReceipt{
		AppType:   profile.AppType,
		ProfileID: profile.ID,
	}
	now := time.Now().UTC().Format(time.RFC3339)

	switch profile.AppType {
	case AppClaude:
		claudeDir := filepath.Join(m.hostHome, ".claude")
		if err := os.MkdirAll(claudeDir, 0o700); err != nil {
			return HostActivationReceipt{}, err
		}
		settingsPath := filepath.Join(claudeDir, "settings.json")
		if prev, readErr := os.ReadFile(settingsPath); readErr == nil {
			_ = os.WriteFile(settingsPath+".provena.bak", prev, 0o600)
			_, _ = m.bundledDB.ExecContext(ctx, `INSERT INTO proxy_live_backup (app_type, original_config, backed_up_at)
				VALUES (?, ?, ?) ON CONFLICT(app_type) DO UPDATE SET original_config = excluded.original_config, backed_up_at = excluded.backed_up_at`,
				AppClaude, string(prev), now)
			receipt.BackupSaved = true
		}
		var pretty any
		outBytes := []byte(profile.RawSettingsConfig)
		if json.Unmarshal(outBytes, &pretty) == nil {
			if formatted, fmtErr := json.MarshalIndent(pretty, "", "  "); fmtErr == nil {
				outBytes = append(formatted, '\n')
			}
		}
		if err := atomicWriteFile0600(settingsPath, outBytes); err != nil {
			return HostActivationReceipt{}, err
		}
		receipt.WrittenFiles = []string{settingsPath}

	case AppCodex:
		codexDir := filepath.Join(m.hostHome, ".codex")
		if err := os.MkdirAll(codexDir, 0o700); err != nil {
			return HostActivationReceipt{}, err
		}
		var cfg struct {
			Auth   map[string]any `json:"auth"`
			Config string         `json:"config"`
		}
		if err := json.Unmarshal([]byte(profile.RawSettingsConfig), &cfg); err != nil {
			return HostActivationReceipt{}, errors.New("档案 settings_config JSON 格式无效")
		}
		configPath := filepath.Join(codexDir, "config.toml")
		authPath := filepath.Join(codexDir, "auth.json")

		backupMap := map[string]string{}
		if prevCfg, readErr := os.ReadFile(configPath); readErr == nil {
			_ = os.WriteFile(configPath+".provena.bak", prevCfg, 0o600)
			backupMap["config"] = string(prevCfg)
			receipt.BackupSaved = true
		}
		if prevAuth, readErr := os.ReadFile(authPath); readErr == nil {
			_ = os.WriteFile(authPath+".provena.bak", prevAuth, 0o600)
			backupMap["auth"] = string(prevAuth)
			receipt.BackupSaved = true
		}
		if receipt.BackupSaved {
			if rawBak, mErr := json.Marshal(backupMap); mErr == nil {
				_, _ = m.bundledDB.ExecContext(ctx, `INSERT INTO proxy_live_backup (app_type, original_config, backed_up_at)
					VALUES (?, ?, ?) ON CONFLICT(app_type) DO UPDATE SET original_config = excluded.original_config, backed_up_at = excluded.backed_up_at`,
					AppCodex, string(rawBak), now)
			}
		}
		if err := atomicWriteFile0600(configPath, []byte(cfg.Config)); err != nil {
			return HostActivationReceipt{}, err
		}
		receipt.WrittenFiles = append(receipt.WrittenFiles, configPath)
		if profile.AuthMode != AuthModeOfficialLogin {
			if cfg.Auth == nil {
				cfg.Auth = map[string]any{}
			}
			authBytes, err := json.MarshalIndent(cfg.Auth, "", "  ")
			if err != nil {
				return HostActivationReceipt{}, err
			}
			if err := atomicWriteFile0600(authPath, append(authBytes, '\n')); err != nil {
				return HostActivationReceipt{}, err
			}
			receipt.WrittenFiles = append(receipt.WrittenFiles, authPath)
		}

	default:
		return HostActivationReceipt{}, ErrInvalidAppType
	}
	return receipt, nil
}

func atomicWriteFile0600(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".ccswitch-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, targetPath)
}

func sqliteURI(filename, options string) string {
	filename = filepath.ToSlash(filename)
	if !strings.HasPrefix(filename, "/") {
		filename = "/" + filename
	}
	dsn := url.URL{Scheme: "file", Path: filename, RawQuery: options}
	return dsn.String()
}
