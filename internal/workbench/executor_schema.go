package workbench

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

const executorV73TablesSchema = `
CREATE TABLE IF NOT EXISTS executor_routing (
	scope TEXT NOT NULL,
	role TEXT NOT NULL,
	engine TEXT NOT NULL,
	ccswitch_profile_id TEXT NOT NULL DEFAULT '',
	max_turns INTEGER NOT NULL DEFAULT 12,
	allow_web_search INTEGER NOT NULL DEFAULT 1,
	enable_peer_mcp INTEGER NOT NULL DEFAULT 1,
	adversarial_policy TEXT NOT NULL DEFAULT 'warn_allow_waive',
	updated_at TEXT NOT NULL,
	PRIMARY KEY (scope, role)
);
CREATE TABLE IF NOT EXISTS executor_runs (
	run_id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	task_id TEXT NOT NULL DEFAULT '',
	turn_id TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL,
	complexity_tier TEXT NOT NULL DEFAULT 'standard',
	engine TEXT NOT NULL,
	profile_id TEXT NOT NULL DEFAULT '',
	resolved_model TEXT NOT NULL DEFAULT '',
	adversarial_status TEXT NOT NULL DEFAULT 'n/a',
	peer_mcp_calls INTEGER NOT NULL DEFAULT 0,
	session_id TEXT NOT NULL DEFAULT '',
	num_turns INTEGER NOT NULL DEFAULT 0,
	repair_attempts INTEGER NOT NULL DEFAULT 0,
	verified_new_dois INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	gate_status TEXT NOT NULL DEFAULT '',
	trace_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_executor_runs_project ON executor_runs(project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_executor_runs_task ON executor_runs(project_id, task_id, created_at DESC);
CREATE TABLE IF NOT EXISTS revision_tickets (
	ticket_id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	review_run_id TEXT NOT NULL,
	finding_number INTEGER NOT NULL,
	category TEXT NOT NULL,
	line_start INTEGER NOT NULL,
	line_end INTEGER NOT NULL,
	quote TEXT NOT NULL DEFAULT '',
	finding TEXT NOT NULL,
	suggestion TEXT NOT NULL,
	evidence_required INTEGER NOT NULL DEFAULT 0,
	recheck_status TEXT NOT NULL DEFAULT 'open',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_revision_tickets_project ON revision_tickets(project_id, review_run_id, finding_number);
`

func migrateExecutorV73(tx *sql.Tx) error {
	if _, err := tx.Exec(executorV73TablesSchema); err != nil {
		return err
	}
	alterStatements := []struct {
		table  string
		column string
		ddl    string
	}{
		{"workspace_versions", "generator_model", `ALTER TABLE workspace_versions ADD COLUMN generator_model TEXT NOT NULL DEFAULT ''`},
		{"projects", "hitl_mode", `ALTER TABLE projects ADD COLUMN hitl_mode TEXT NOT NULL DEFAULT ''`},
		{"projects", "blackboard_sha256", `ALTER TABLE projects ADD COLUMN blackboard_sha256 TEXT NOT NULL DEFAULT ''`},
		{"project_patch_requests", "hitl_mode", `ALTER TABLE project_patch_requests ADD COLUMN hitl_mode TEXT`},
	}
	for _, stmt := range alterStatements {
		exists, err := tableHasColumn(tx, stmt.table, stmt.column)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(stmt.ddl); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(`PRAGMA user_version = 73`)
	return err
}

func tableHasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ExecutorRunRecord is the persisted immutable audit receipt stored in executor_runs.
type ExecutorRunRecord struct {
	RunID             string               `json:"runId"`
	ProjectID         string               `json:"projectId"`
	TaskID            string               `json:"taskId,omitempty"`
	TurnID            string               `json:"turnId,omitempty"`
	Role              executor.Role        `json:"role"`
	ComplexityTier    string               `json:"complexityTier"`
	Engine            executor.EngineKind  `json:"engine"`
	ProfileID         string               `json:"profileId,omitempty"`
	ResolvedModel     string               `json:"resolvedModel,omitempty"`
	AdversarialStatus string               `json:"adversarialStatus"`
	PeerMCPCalls      int                  `json:"peerMcpCalls"`
	SessionID         string               `json:"sessionId,omitempty"`
	NumTurns          int                  `json:"numTurns"`
	RepairAttempts    int                  `json:"repairAttempts"`
	VerifiedNewDOIs   int                  `json:"verifiedNewDois"`
	InputTokens       int64                `json:"inputTokens"`
	CachedTokens      int64                `json:"cachedTokens"`
	OutputTokens      int64                `json:"outputTokens"`
	DurationMs        int64                `json:"durationMs"`
	GateStatus        string               `json:"gateStatus"`
	Events            []executor.ExecEvent `json:"events,omitempty"`
	CreatedAt         string               `json:"createdAt"`
}

func (s *Store) listEffectiveRoutes(ctx context.Context, projectID string) ([]ccswitch.RoleRoute, error) {
	defaults := ccswitch.DefaultRoutes()
	byRole := make(map[executor.Role]ccswitch.RoleRoute, len(defaults))
	for _, r := range defaults {
		byRole[r.Role] = r
	}

	loadScope := func(scope string) error {
		rows, err := s.db.QueryContext(ctx, `SELECT scope, role, engine, ccswitch_profile_id, max_turns,
			allow_web_search, enable_peer_mcp, adversarial_policy, updated_at
			FROM executor_routing WHERE scope = ?`, scope)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return nil
			}
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r ccswitch.RoleRoute
			var roleStr, engineStr string
			var webInt, mcpInt int
			if err := rows.Scan(&r.Scope, &roleStr, &engineStr, &r.ProfileID, &r.MaxTurns,
				&webInt, &mcpInt, &r.AdversarialPolicy, &r.UpdatedAt); err != nil {
				return err
			}
			r.Role = executor.Role(roleStr)
			r.Engine = executor.EngineKind(engineStr)
			r.AllowWebSearch = webInt != 0
			r.EnablePeerMCP = mcpInt != 0
			if executor.ValidRole(r.Role) {
				byRole[r.Role] = r
			}
		}
		return rows.Err()
	}

	if err := loadScope("global"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(projectID) != "" {
		if err := loadScope(projectID); err != nil {
			return nil, err
		}
	}

	out := make([]ccswitch.RoleRoute, 0, len(defaults))
	for _, role := range executor.AllRoles() {
		if r, ok := byRole[role]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *Store) upsertRoleRoutes(ctx context.Context, scope string, routes []ccswitch.RoleRoute) error {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "global"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(createdAtLayout)
	for _, r := range routes {
		if !executor.ValidRole(r.Role) {
			return fmt.Errorf("未知角色槽位 %q", r.Role)
		}
		if !executor.ValidEngine(r.Engine) {
			return fmt.Errorf("未知执行引擎 %q", r.Engine)
		}
		if r.MaxTurns < 1 || r.MaxTurns > 50 {
			r.MaxTurns = 12
		}
		policy := strings.TrimSpace(r.AdversarialPolicy)
		if policy == "" {
			_ = tx.QueryRowContext(ctx, `SELECT adversarial_policy FROM executor_routing WHERE scope = ? AND role = ?`, scope, string(r.Role)).Scan(&policy)
			policy = strings.TrimSpace(policy)
		}
		if policy == "" && scope != "global" {
			_ = tx.QueryRowContext(ctx, `SELECT adversarial_policy FROM executor_routing WHERE scope = 'global' AND role = ?`, string(r.Role)).Scan(&policy)
			policy = strings.TrimSpace(policy)
		}
		if policy == "" {
			if r.Role == executor.RoleBlindReview {
				policy = ccswitch.AdversarialPolicyWarnAllowWaive
			} else {
				policy = ccswitch.AdversarialPolicyDisabled
			}
		}
		webInt := 0
		if r.AllowWebSearch {
			webInt = 1
		}
		mcpInt := 0
		if r.EnablePeerMCP {
			mcpInt = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO executor_routing
			(scope, role, engine, ccswitch_profile_id, max_turns, allow_web_search, enable_peer_mcp, adversarial_policy, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(scope, role) DO UPDATE SET
				engine = excluded.engine,
				ccswitch_profile_id = excluded.ccswitch_profile_id,
				max_turns = excluded.max_turns,
				allow_web_search = excluded.allow_web_search,
				enable_peer_mcp = excluded.enable_peer_mcp,
				adversarial_policy = excluded.adversarial_policy,
				updated_at = excluded.updated_at`,
			scope, string(r.Role), string(r.Engine), strings.TrimSpace(r.ProfileID),
			r.MaxTurns, webInt, mcpInt, policy, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) saveExecutorRun(ctx context.Context, rec ExecutorRunRecord) error {
	if rec.RunID == "" {
		rec.RunID = rand.Text()
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = time.Now().UTC().Format(createdAtLayout)
	}
	if rec.ComplexityTier == "" {
		rec.ComplexityTier = executor.ComplexityStandard
	}
	if rec.AdversarialStatus == "" {
		rec.AdversarialStatus = executor.AdversarialNA
	}
	traceBytes, err := json.Marshal(rec.Events)
	if err != nil || len(rec.Events) == 0 {
		traceBytes = []byte("[]")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO executor_runs
		(run_id, project_id, task_id, turn_id, role, complexity_tier, engine, profile_id, resolved_model,
		 adversarial_status, peer_mcp_calls, session_id, num_turns, repair_attempts, verified_new_dois,
		 input_tokens, cached_tokens, output_tokens, duration_ms, gate_status, trace_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET
			resolved_model = excluded.resolved_model,
			adversarial_status = excluded.adversarial_status,
			peer_mcp_calls = excluded.peer_mcp_calls,
			session_id = excluded.session_id,
			num_turns = excluded.num_turns,
			repair_attempts = excluded.repair_attempts,
			verified_new_dois = excluded.verified_new_dois,
			input_tokens = excluded.input_tokens,
			cached_tokens = excluded.cached_tokens,
			output_tokens = excluded.output_tokens,
			duration_ms = excluded.duration_ms,
			gate_status = excluded.gate_status,
			trace_json = excluded.trace_json`,
		rec.RunID, rec.ProjectID, rec.TaskID, rec.TurnID, string(rec.Role), rec.ComplexityTier,
		string(rec.Engine), rec.ProfileID, rec.ResolvedModel, rec.AdversarialStatus,
		rec.PeerMCPCalls, rec.SessionID, rec.NumTurns, rec.RepairAttempts, rec.VerifiedNewDOIs,
		rec.InputTokens, rec.CachedTokens, rec.OutputTokens, rec.DurationMs, rec.GateStatus,
		string(traceBytes), rec.CreatedAt)
	return err
}

func (s *Store) listExecutorRuns(ctx context.Context, projectID string, limit int) ([]ExecutorRunRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, project_id, task_id, turn_id, role, complexity_tier,
		engine, profile_id, resolved_model, adversarial_status, peer_mcp_calls, session_id, num_turns,
		repair_attempts, verified_new_dois, input_tokens, cached_tokens, output_tokens, duration_ms,
		gate_status, created_at
		FROM executor_runs WHERE project_id = ? ORDER BY created_at DESC LIMIT ?`, projectID, limit)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []ExecutorRunRecord{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := make([]ExecutorRunRecord, 0, limit)
	for rows.Next() {
		var r ExecutorRunRecord
		var roleStr, engStr string
		if err := rows.Scan(&r.RunID, &r.ProjectID, &r.TaskID, &r.TurnID, &roleStr, &r.ComplexityTier,
			&engStr, &r.ProfileID, &r.ResolvedModel, &r.AdversarialStatus, &r.PeerMCPCalls, &r.SessionID,
			&r.NumTurns, &r.RepairAttempts, &r.VerifiedNewDOIs, &r.InputTokens, &r.CachedTokens,
			&r.OutputTokens, &r.DurationMs, &r.GateStatus, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Role = executor.Role(roleStr)
		r.Engine = executor.EngineKind(engStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) loadTaskExecutorTrace(ctx context.Context, projectID, taskID string) (ExecutorRunRecord, error) {
	var r ExecutorRunRecord
	var roleStr, engStr, traceJSON string
	err := s.db.QueryRowContext(ctx, `SELECT run_id, project_id, task_id, turn_id, role, complexity_tier,
		engine, profile_id, resolved_model, adversarial_status, peer_mcp_calls, session_id, num_turns,
		repair_attempts, verified_new_dois, input_tokens, cached_tokens, output_tokens, duration_ms,
		gate_status, trace_json, created_at
		FROM executor_runs WHERE project_id = ? AND task_id = ? ORDER BY created_at DESC LIMIT 1`,
		projectID, taskID).Scan(&r.RunID, &r.ProjectID, &r.TaskID, &r.TurnID, &roleStr, &r.ComplexityTier,
		&engStr, &r.ProfileID, &r.ResolvedModel, &r.AdversarialStatus, &r.PeerMCPCalls, &r.SessionID,
		&r.NumTurns, &r.RepairAttempts, &r.VerifiedNewDOIs, &r.InputTokens, &r.CachedTokens,
		&r.OutputTokens, &r.DurationMs, &r.GateStatus, &traceJSON, &r.CreatedAt)
	if err != nil {
		return ExecutorRunRecord{}, err
	}
	r.Role = executor.Role(roleStr)
	r.Engine = executor.EngineKind(engStr)
	_ = json.Unmarshal([]byte(traceJSON), &r.Events)
	return r, nil
}

func (s *Store) setWorkspaceGeneratorModel(ctx context.Context, versionID, modelID string) error {
	if strings.TrimSpace(versionID) == "" || strings.TrimSpace(modelID) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE workspace_versions SET generator_model = ? WHERE version_id = ?`,
		strings.TrimSpace(modelID), versionID)
	if err != nil && strings.Contains(err.Error(), "no such column") {
		return nil
	}
	return err
}

func (s *Store) getWorkspaceGeneratorModel(ctx context.Context, versionID string) string {
	if strings.TrimSpace(versionID) == "" {
		return ""
	}
	var model string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(generator_model, '') FROM workspace_versions WHERE version_id = ?`, versionID).Scan(&model)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(model)
}

func projectHITLModeInTx(ctx context.Context, tx *sql.Tx, projectID string) (string, error) {
	var mode string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(hitl_mode, '') FROM projects WHERE project_id = ?`, projectID).Scan(&mode)
	if err != nil {
		return "", err
	}
	return normalizeHITLModeOrDefault(mode), nil
}

func (s *Store) getProjectHITLMode(ctx context.Context, projectID string) string {
	var mode string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(hitl_mode, '') FROM projects WHERE project_id = ?`, projectID).Scan(&mode)
	if err != nil {
		return hitlCoPilot
	}
	return normalizeHITLModeOrDefault(mode)
}

func (s *Store) setProjectHITLMode(ctx context.Context, projectID, mode string) (string, error) {
	norm, ok := parseHITLMode(mode)
	if !ok {
		return "", errors.New("HITL 模式必须是 co-pilot、gate-auto 或 step-by-step")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET hitl_mode = ? WHERE project_id = ?`, norm, projectID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", sql.ErrNoRows
	}
	return norm, nil
}

func (s *Store) setProjectBlackboardSHA(ctx context.Context, projectID, digest string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE projects SET blackboard_sha256 = ? WHERE project_id = ?`, digest, projectID)
}
