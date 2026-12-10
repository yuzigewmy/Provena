package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

const executorV73Schema = `
	CREATE TABLE executor_routing (
		project_id TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL,
		engine TEXT NOT NULL CHECK (engine IN ('claude-cli', 'codex-cli', 'direct-http', 'mock')),
		app_type TEXT NOT NULL DEFAULT 'claude' CHECK (app_type IN ('claude', 'codex')),
		ccswitch_profile_id TEXT NOT NULL DEFAULT '',
		model_override TEXT NOT NULL DEFAULT '',
		max_turns INTEGER NOT NULL DEFAULT 12 CHECK (max_turns BETWEEN 1 AND 50),
		allow_web_search INTEGER NOT NULL DEFAULT 1 CHECK (allow_web_search IN (0, 1)),
		updated_at TEXT NOT NULL,
		PRIMARY KEY (project_id, role)
	);

	CREATE TABLE executor_runs (
		run_id TEXT NOT NULL PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE,
		task_id TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL,
		complexity_tier TEXT NOT NULL DEFAULT 'standard',
		engine TEXT NOT NULL,
		profile_id TEXT NOT NULL DEFAULT '',
		resolved_model TEXT NOT NULL DEFAULT '',
		adversarial_status TEXT NOT NULL DEFAULT 'n/a' CHECK (adversarial_status IN ('n/a', 'heterogeneous_verified', 'same_model_waived')),
		peer_mcp_calls INTEGER NOT NULL DEFAULT 0,
		session_id TEXT NOT NULL DEFAULT '',
		num_turns INTEGER NOT NULL DEFAULT 0,
		repair_attempts INTEGER NOT NULL DEFAULT 0,
		verified_new_dois INTEGER NOT NULL DEFAULT 0,
		input_tokens INTEGER NOT NULL DEFAULT 0,
		cached_tokens INTEGER NOT NULL DEFAULT 0,
		output_tokens INTEGER NOT NULL DEFAULT 0,
		duration_ms INTEGER NOT NULL DEFAULT 0,
		gate_status TEXT NOT NULL DEFAULT 'pending',
		created_at TEXT NOT NULL
	);
	CREATE INDEX executor_runs_project_created ON executor_runs(project_id, created_at DESC);

	ALTER TABLE workspace_versions ADD COLUMN generator_model TEXT NOT NULL DEFAULT '';

	PRAGMA user_version = 73;
`

type ExecutorRoleBinding struct {
	Role              executor.Role       `json:"role"`
	Engine            executor.EngineKind `json:"engine"`
	AppType           string              `json:"appType"`
	CCSwitchProfileID string              `json:"ccswitchProfileId"`
	ProfileName       string              `json:"profileName,omitempty"`
	ResolvedModel     string              `json:"resolvedModel,omitempty"`
	ModelOverride     string              `json:"modelOverride,omitempty"`
	MaxTurns          int                 `json:"maxTurns"`
	AllowWebSearch    bool                `json:"allowWebSearch"`
	Configured        bool                `json:"configured"`
	InheritedFrom     string              `json:"inheritedFrom,omitempty"` // e.g. "global" | "workflow_execute" | "default"
	UpdatedAt         string              `json:"updatedAt,omitempty"`
}

type ExecutorRunReceipt struct {
	RunID             string              `json:"runId"`
	ProjectID         string              `json:"projectId"`
	TaskID            string              `json:"taskId,omitempty"`
	Role              executor.Role       `json:"role"`
	ComplexityTier    string              `json:"complexityTier"`
	Engine            executor.EngineKind `json:"engine"`
	ProfileID         string              `json:"profileId"`
	ResolvedModel     string              `json:"resolvedModel"`
	AdversarialStatus string              `json:"adversarialStatus"`
	PeerMCPCalls      int                 `json:"peerMcpCalls"`
	SessionID         string              `json:"sessionId,omitempty"`
	NumTurns          int                 `json:"numTurns"`
	RepairAttempts    int                 `json:"repairAttempts"`
	VerifiedNewDOIs   int                 `json:"verifiedNewDois"`
	InputTokens       int                 `json:"inputTokens"`
	CachedTokens      int                 `json:"cachedTokens"`
	OutputTokens      int                 `json:"outputTokens"`
	DurationMs        int64               `json:"durationMs"`
	GateStatus        string              `json:"gateStatus"`
	CreatedAt         string              `json:"createdAt"`
}

func allRoutingSlots() []executor.Role {
	return []executor.Role{
		executor.RoleWorkflowExecute,
		executor.SlotDeepExecute,
		executor.RoleBlindReview,
		executor.RoleRevision,
		executor.RoleConversation,
		executor.RoleSelectionEdit,
		executor.RoleMultimodal,
	}
}

func defaultSlotBinding(slot executor.Role) ExecutorRoleBinding {
	switch slot {
	case executor.SlotDeepExecute:
		return ExecutorRoleBinding{
			Role:           executor.SlotDeepExecute,
			Engine:         executor.EngineClaudeCLI,
			AppType:        ccswitch.AppClaude,
			MaxTurns:       20,
			AllowWebSearch: true,
			InheritedFrom:  string(executor.RoleWorkflowExecute),
		}
	case executor.RoleBlindReview:
		return ExecutorRoleBinding{
			Role:           executor.RoleBlindReview,
			Engine:         executor.EngineCodexCLI,
			AppType:        ccswitch.AppCodex,
			MaxTurns:       6,
			AllowWebSearch: true,
			InheritedFrom:  "default",
		}
	case executor.RoleRevision:
		return ExecutorRoleBinding{
			Role:           executor.RoleRevision,
			Engine:         executor.EngineClaudeCLI,
			AppType:        ccswitch.AppClaude,
			MaxTurns:       12,
			AllowWebSearch: true,
			InheritedFrom:  string(executor.RoleWorkflowExecute),
		}
	case executor.RoleConversation:
		return ExecutorRoleBinding{
			Role:           executor.RoleConversation,
			Engine:         executor.EngineClaudeCLI,
			AppType:        ccswitch.AppClaude,
			MaxTurns:       6,
			AllowWebSearch: true,
			InheritedFrom:  "default",
		}
	case executor.RoleSelectionEdit:
		return ExecutorRoleBinding{
			Role:           executor.RoleSelectionEdit,
			Engine:         executor.EngineDirectHTTP,
			AppType:        ccswitch.AppClaude,
			MaxTurns:       1,
			AllowWebSearch: false,
			InheritedFrom:  string(executor.RoleWorkflowExecute),
		}
	case executor.RoleMultimodal:
		return ExecutorRoleBinding{
			Role:           executor.RoleMultimodal,
			Engine:         executor.EngineDirectHTTP,
			AppType:        ccswitch.AppCodex,
			MaxTurns:       1,
			AllowWebSearch: false,
			InheritedFrom:  "default",
		}
	default:
		return ExecutorRoleBinding{
			Role:           executor.RoleWorkflowExecute,
			Engine:         executor.EngineClaudeCLI,
			AppType:        ccswitch.AppClaude,
			MaxTurns:       12,
			AllowWebSearch: true,
			InheritedFrom:  "default",
		}
	}
}

func (s *Store) ConfigureRuntimePaths(runtimeDir, agentsRoot string) {
	s.executorMu.Lock()
	s.runtimeDir = strings.TrimSpace(runtimeDir)
	s.agentsRootDir = strings.TrimSpace(agentsRoot)
	s.executorMu.Unlock()
}

func (s *Store) SetCCSwitchHostOverrides(hostHome, hostDB string) {
	s.executorMu.Lock()
	s.ccswitchHostHome = strings.TrimSpace(hostHome)
	s.ccswitchHostDB = strings.TrimSpace(hostDB)
	s.executorMu.Unlock()
}

func (s *Store) SyncLegacyEnvToCCSwitch(ctx context.Context, baseURL, apiKey, model string) error {
	mgr, err := s.CCSwitch()
	if err != nil {
		return err
	}
	return mgr.UpsertLegacyEnvProfile(ctx, baseURL, apiKey, model)
}

func (s *Store) CCSwitch() (*ccswitch.Manager, error) {
	s.executorMu.Lock()
	defer s.executorMu.Unlock()
	if s.ccswitch != nil {
		return s.ccswitch, nil
	}
	dataRoot := filepath.Dir(s.objectsDir)
	mgr, err := ccswitch.Open(ccswitch.Config{
		BundledDBPath: filepath.Join(dataRoot, "cc-switch", ccswitch.DefaultDatabaseFilename),
		HostHomeDir:   s.ccswitchHostHome,
		HostDBPath:    s.ccswitchHostDB,
	})
	if err != nil {
		return nil, err
	}
	s.ccswitch = mgr
	return mgr, nil
}

func (s *Store) ExecutorRuntime() (*executor.DefaultRuntime, error) {
	mgr, err := s.CCSwitch()
	if err != nil {
		return nil, err
	}
	s.executorMu.Lock()
	defer s.executorMu.Unlock()
	if s.executorRT != nil {
		return s.executorRT, nil
	}
	dataRoot := filepath.Dir(s.objectsDir)
	agentsRoot := s.agentsRootDir
	if agentsRoot == "" {
		agentsRoot = discoverAgentsRoot()
	}
	rt, err := executor.NewRuntime(executor.RuntimeConfig{
		DataDir:      dataRoot,
		AgentsRoot:   agentsRoot,
		RuntimeDir:   s.runtimeDir,
		AllowHostCLI: true,
		CCSwitch:     mgr,
		ResolveRoute: s.resolveExecutorRoute,
		Adapters: []executor.Adapter{
			executor.NewClaudeCLIAdapter(),
			executor.NewCodexCLIAdapter(),
			executor.NewDirectHTTPAdapter(),
			executor.NewMockAdapter(nil),
		},
	})
	if err != nil {
		return nil, err
	}
	s.executorRT = rt
	return rt, nil
}

func discoverAgentsRoot() string {
	for _, rel := range []string{".agents", filepath.Join("..", "..", ".agents")} {
		if info, err := os.Stat(rel); err == nil && info.IsDir() {
			if abs, absErr := filepath.Abs(rel); absErr == nil {
				return abs
			}
			return rel
		}
	}
	return ""
}

func (s *Store) readStoredRoutingMap(ctx context.Context, projectID string) (map[executor.Role]ExecutorRoleBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT role, engine, app_type, ccswitch_profile_id, model_override, max_turns, allow_web_search, updated_at
		FROM executor_routing WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[executor.Role]ExecutorRoleBinding)
	for rows.Next() {
		var b ExecutorRoleBinding
		var roleStr, engineStr string
		var allowWeb int
		if err := rows.Scan(&roleStr, &engineStr, &b.AppType, &b.CCSwitchProfileID, &b.ModelOverride, &b.MaxTurns, &allowWeb, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.Role = executor.Role(roleStr)
		b.Engine = executor.EngineKind(engineStr)
		b.AllowWebSearch = allowWeb != 0
		out[b.Role] = b
	}
	return out, rows.Err()
}

// ListExecutorRouting resolves the 6 primary roles + deep_execute Beast Mode slot,
// merging built-in defaults -> global DB bindings -> optional project overrides -> live CC-Switch profiles.
func (s *Store) ListExecutorRouting(ctx context.Context, projectID string) ([]ExecutorRoleBinding, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		if _, err := s.getProject(ctx, projectID); err != nil {
			return nil, err
		}
	}
	globalMap, err := s.readStoredRoutingMap(ctx, "")
	if err != nil {
		return nil, err
	}
	var projectMap map[executor.Role]ExecutorRoleBinding
	if projectID != "" {
		projectMap, err = s.readStoredRoutingMap(ctx, projectID)
		if err != nil {
			return nil, err
		}
	}

	var profiles []ccswitch.Profile
	if mgr, mgrErr := s.CCSwitch(); mgrErr == nil {
		profiles, _ = mgr.ListProfiles(ctx, "")
	}

	resolvedBySlot := make(map[executor.Role]ExecutorRoleBinding, len(allRoutingSlots()))
	// Resolve workflow_execute first so dependent slots (deep_execute, revision, selection_edit) can inherit cleanly.
	ordered := allRoutingSlots()
	for _, slot := range ordered {
		binding := defaultSlotBinding(slot)
		explicit := false
		if gb, ok := globalMap[slot]; ok {
			binding = gb
			binding.InheritedFrom = "global"
			explicit = true
		}
		if projectID != "" {
			if pb, ok := projectMap[slot]; ok {
				binding = pb
				binding.InheritedFrom = "project"
				explicit = true
			}
		}

		if !explicit && (slot == executor.SlotDeepExecute || slot == executor.RoleRevision || slot == executor.RoleSelectionEdit) {
			if wf, hasWF := resolvedBySlot[executor.RoleWorkflowExecute]; hasWF && wf.CCSwitchProfileID != "" {
				if slot != executor.RoleSelectionEdit {
					binding.Engine = wf.Engine
				}
				binding.AppType = wf.AppType
				binding.CCSwitchProfileID = wf.CCSwitchProfileID
				if binding.ModelOverride == "" {
					binding.ModelOverride = wf.ModelOverride
				}
				binding.InheritedFrom = string(executor.RoleWorkflowExecute)
			}
		}

		enrichBindingWithProfile(&binding, profiles)
		resolvedBySlot[slot] = binding
	}

	result := make([]ExecutorRoleBinding, 0, len(ordered))
	for _, slot := range ordered {
		result = append(result, resolvedBySlot[slot])
	}
	return result, nil
}

func enrichBindingWithProfile(b *ExecutorRoleBinding, profiles []ccswitch.Profile) {
	if b.AppType == "" {
		if b.Engine == executor.EngineCodexCLI {
			b.AppType = ccswitch.AppCodex
		} else {
			b.AppType = ccswitch.AppClaude
		}
	}

	var matched *ccswitch.Profile
	if b.CCSwitchProfileID != "" {
		for i := range profiles {
			if profiles[i].ID == b.CCSwitchProfileID && (b.AppType == "" || profiles[i].AppType == b.AppType) {
				matched = &profiles[i]
				break
			}
		}
	}
	// Auto-bind to active current configured profile for the target appType when unset.
	if matched == nil && b.CCSwitchProfileID == "" {
		for i := range profiles {
			if profiles[i].AppType == b.AppType && profiles[i].IsCurrent && profiles[i].Configured {
				matched = &profiles[i]
				break
			}
		}
		if matched == nil {
			for i := range profiles {
				if profiles[i].AppType == b.AppType && profiles[i].Configured {
					matched = &profiles[i]
					break
				}
			}
		}
		// Single-card fallback: if user only configured one provider family (e.g. legacy-env-default in codex),
		// allow direct-http or unconfigured slots to bind to it rather than staying unconfigured.
		if matched == nil && b.Engine == executor.EngineDirectHTTP {
			for i := range profiles {
				if profiles[i].Configured {
					matched = &profiles[i]
					break
				}
			}
		}
	}

	if matched != nil {
		b.CCSwitchProfileID = matched.ID
		b.AppType = matched.AppType
		b.ProfileName = matched.Name
		b.Configured = matched.Configured
		b.ResolvedModel = matched.Model
	}
	if strings.TrimSpace(b.ModelOverride) != "" {
		b.ResolvedModel = strings.TrimSpace(b.ModelOverride)
	}
}

type UpsertRoutingSlotInput struct {
	Role              executor.Role       `json:"role"`
	Engine            executor.EngineKind `json:"engine"`
	AppType           string              `json:"appType,omitempty"`
	CCSwitchProfileID string              `json:"ccswitchProfileId"`
	ModelOverride     string              `json:"modelOverride,omitempty"`
	MaxTurns          int                 `json:"maxTurns"`
	AllowWebSearch    *bool               `json:"allowWebSearch,omitempty"`
}

func (s *Store) SaveExecutorRouting(ctx context.Context, projectID string, slots []UpsertRoutingSlotInput) ([]ExecutorRoleBinding, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		if _, err := s.getProject(ctx, projectID); err != nil {
			return nil, err
		}
	}
	if len(slots) == 0 {
		return nil, errors.New("请至少提交一项角色路由配置")
	}

	mgr, err := s.CCSwitch()
	if err != nil {
		return nil, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(createdAtLayout)
	for _, item := range slots {
		if !executor.ValidRoleOrSlot(item.Role) {
			return nil, errors.New("不支持的执行器角色槽位: " + string(item.Role))
		}
		if !executor.ValidEngineKind(item.Engine) {
			return nil, errors.New("不支持的执行引擎类型: " + string(item.Engine))
		}
		appType := strings.TrimSpace(item.AppType)
		if appType == "" {
			if item.Engine == executor.EngineCodexCLI {
				appType = ccswitch.AppCodex
			} else {
				appType = ccswitch.AppClaude
			}
		}
		if !ccswitch.ValidAppType(appType) {
			return nil, ccswitch.ErrInvalidAppType
		}
		profID := strings.TrimSpace(item.CCSwitchProfileID)
		if profID != "" {
			if _, resolveErr := mgr.ResolveCredentials(ctx, appType, profID); resolveErr != nil {
				return nil, resolveErr
			}
		}
		maxTurns := item.MaxTurns
		if maxTurns <= 0 {
			maxTurns = defaultSlotBinding(item.Role).MaxTurns
		}
		if maxTurns < 1 || maxTurns > 50 {
			return nil, errors.New("maxTurns 必须在 1 至 50 之间")
		}
		allowWeb := defaultSlotBinding(item.Role).AllowWebSearch
		if item.AllowWebSearch != nil {
			allowWeb = *item.AllowWebSearch
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO executor_routing
			(project_id, role, engine, app_type, ccswitch_profile_id, model_override, max_turns, allow_web_search, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(project_id, role) DO UPDATE SET
				engine = excluded.engine,
				app_type = excluded.app_type,
				ccswitch_profile_id = excluded.ccswitch_profile_id,
				model_override = excluded.model_override,
				max_turns = excluded.max_turns,
				allow_web_search = excluded.allow_web_search,
				updated_at = excluded.updated_at`,
			projectID, string(item.Role), string(item.Engine), appType, profID,
			strings.TrimSpace(item.ModelOverride), maxTurns, boolToInt(allowWeb), now); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListExecutorRouting(ctx, projectID)
}

func (s *Store) resolveExecutorRoute(ctx context.Context, projectID string, role executor.Role, complexityTier string) (executor.RoleRoute, error) {
	bindings, err := s.ListExecutorRouting(ctx, projectID)
	if err != nil {
		return executor.RoleRoute{}, err
	}
	bySlot := make(map[executor.Role]ExecutorRoleBinding, len(bindings))
	for _, b := range bindings {
		bySlot[b.Role] = b
	}

	target := bySlot[role]
	if role == executor.RoleWorkflowExecute && complexityTier == executor.ComplexityDeep {
		if deep, ok := bySlot[executor.SlotDeepExecute]; ok && deep.Configured {
			target = deep
			if target.MaxTurns < 20 {
				target.MaxTurns = 20
			}
		} else {
			target.MaxTurns = max(target.MaxTurns, 20)
		}
	}

	return executor.RoleRoute{
		Engine:         target.Engine,
		AppType:        target.AppType,
		ProfileID:      target.CCSwitchProfileID,
		ModelOverride:  target.ModelOverride,
		MaxTurns:       target.MaxTurns,
		AllowWebSearch: target.AllowWebSearch,
	}, nil
}

func (s *Store) RecordExecutorRun(ctx context.Context, rec ExecutorRunReceipt) error {
	if rec.CreatedAt == "" {
		rec.CreatedAt = time.Now().UTC().Format(createdAtLayout)
	}
	if rec.ComplexityTier == "" {
		rec.ComplexityTier = executor.ComplexityStandard
	}
	if rec.AdversarialStatus == "" {
		rec.AdversarialStatus = executor.AdversarialNotApplicable
	}
	if rec.GateStatus == "" {
		rec.GateStatus = "passed"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO executor_runs (
		run_id, project_id, task_id, role, complexity_tier, engine, profile_id, resolved_model,
		adversarial_status, peer_mcp_calls, session_id, num_turns, repair_attempts, verified_new_dois,
		input_tokens, cached_tokens, output_tokens, duration_ms, gate_status, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.RunID, rec.ProjectID, rec.TaskID, string(rec.Role), rec.ComplexityTier,
		string(rec.Engine), rec.ProfileID, rec.ResolvedModel, rec.AdversarialStatus,
		rec.PeerMCPCalls, rec.SessionID, rec.NumTurns, rec.RepairAttempts, rec.VerifiedNewDOIs,
		rec.InputTokens, rec.CachedTokens, rec.OutputTokens, rec.DurationMs, rec.GateStatus, rec.CreatedAt)
	return err
}

func (s *Store) SetWorkspaceVersionGeneratorModel(ctx context.Context, projectID, versionID, generatorModel string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workspace_versions SET generator_model = ?
		WHERE project_id = ? AND version_id = ?`, strings.TrimSpace(generatorModel), projectID, versionID)
	return err
}

func (s *Store) WorkspaceVersionGeneratorModel(ctx context.Context, projectID, versionID string) (string, error) {
	var model string
	err := s.db.QueryRowContext(ctx, `SELECT generator_model FROM workspace_versions
		WHERE project_id = ? AND version_id = ?`, projectID, versionID).Scan(&model)
	return model, err
}

type AdversarialCheckReport struct {
	OK                bool   `json:"ok"`
	AdversarialStatus string `json:"adversarialStatus"`
	GeneratorModel    string `json:"generatorModel,omitempty"`
	ReviewerModel     string `json:"reviewerModel,omitempty"`
	ReviewerEngine    string `json:"reviewerEngine,omitempty"`
	ReviewerProfileID string `json:"reviewerProfileId,omitempty"`
	WarningMessage    string `json:"warningMessage,omitempty"`
}

func (s *Store) CheckBlindReviewAdversarial(ctx context.Context, projectID, versionID string, waive bool) (AdversarialCheckReport, error) {
	generatorModel, err := s.WorkspaceVersionGeneratorModel(ctx, projectID, versionID)
	if err != nil {
		return AdversarialCheckReport{}, err
	}
	bindings, err := s.ListExecutorRouting(ctx, projectID)
	if err != nil {
		return AdversarialCheckReport{}, err
	}
	var reviewBinding ExecutorRoleBinding
	for _, b := range bindings {
		if b.Role == executor.RoleBlindReview {
			reviewBinding = b
			break
		}
	}
	advStatus, advErr := executor.EvaluateAdversarialPolicy(executor.RoleBlindReview, reviewBinding.ResolvedModel, generatorModel, waive)
	report := AdversarialCheckReport{
		OK:                advErr == nil,
		AdversarialStatus: advStatus,
		GeneratorModel:    generatorModel,
		ReviewerModel:     reviewBinding.ResolvedModel,
		ReviewerEngine:    string(reviewBinding.Engine),
		ReviewerProfileID: reviewBinding.CCSwitchProfileID,
	}
	if errors.Is(advErr, executor.ErrSameModelReviewWarning) {
		report.WarningMessage = advErr.Error()
		return report, advErr
	}
	return report, advErr
}
