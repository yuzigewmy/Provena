package workbench

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
	"research-agent/internal/inference"
	"research-agent/internal/literature"
	"research-agent/internal/runtimepkg"
)

// ExecutorBridge is the unified runtime coordinator embedded into Workbench Store/Handler.
// It bridges CC-Switch profiles, bundled runtime/ binaries, loopback zero-secret proxy,
// in-step peer-critic MCP bridge, 3-source citation quorum verification, and live SSE traces.
type ExecutorBridge struct {
	ProvenaDir    string
	Store         *Store
	CCSwitch      *ccswitch.Manager
	Locator       *runtimepkg.Locator
	Proxy         *executor.CredentialProxy
	PeerMCP       *executor.PeerCriticMCPBridge
	Coordinator   *executor.Coordinator
	Quorum        *literature.QuorumVerifier
	RepoAgentsDir string
	Traces        *taskTraceHub
	MockRuntime   executor.Runtime // Optional test override; nil in production
}

// NewExecutorBridge initializes the v1.2 runtime control plane strictly isolated inside
// provenaRoot (normalized to <root>/.provena/{runtime,cc-switch,homes,runs}).
func NewExecutorBridge(store *Store, provenaRoot, repoAgentsDir, loopbackOrigin string) (*ExecutorBridge, error) {
	provenaDir, err := ccswitch.NormalizeProvenaDir(provenaRoot)
	if err != nil {
		return nil, err
	}
	ccMgr, err := ccswitch.Open(provenaDir)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(repoAgentsDir) == "" {
		repoAgentsDir = discoverAgentsDir()
	}
	runtimeDir := filepath.Join(provenaDir, "runtime")
	if envRT := strings.TrimSpace(os.Getenv(runtimepkg.EnvRuntimeDir)); envRT != "" {
		runtimeDir = envRT
	}
	loc := runtimepkg.NewLocator(runtimeDir)
	proxy := executor.NewCredentialProxy(loopbackOrigin)
	peerMCP := executor.NewPeerCriticMCPBridge(loopbackOrigin)

	bridge := &ExecutorBridge{
		ProvenaDir:    provenaDir,
		Store:         store,
		CCSwitch:      ccMgr,
		Locator:       loc,
		Proxy:         proxy,
		PeerMCP:       peerMCP,
		Quorum:        literature.NewQuorumVerifier(nil),
		RepoAgentsDir: repoAgentsDir,
		Traces:        newTaskTraceHub(),
	}

	runsRoot := filepath.Join(provenaDir, "runs")
	_ = os.MkdirAll(runsRoot, 0o700)
	runtimePaths := []string{}
	if nodeSt := loc.ResolveNode(); nodeSt.Ready && nodeSt.Command != "" {
		runtimePaths = append(runtimePaths, executor.PrependDirOf(nodeSt.Command))
	}

	bridge.Coordinator = &executor.Coordinator{
		RunsRoot:      runsRoot,
		RepoAgentsDir: repoAgentsDir,
		Proxy:         proxy,
		PeerMCP:       peerMCP,
		RuntimePaths:  runtimePaths,
		ClaudeBinary: func() (string, []string, bool) {
			st := loc.ResolveClaudeCLI()
			return st.Command, st.ArgsPrefix, st.Ready
		},
		CodexBinary: func() (string, []string, bool) {
			st := loc.ResolveCodexCLI()
			return st.Command, st.ArgsPrefix, st.Ready
		},
		Resolve: bridge.ResolveDispatch,
	}
	return bridge, nil
}

// Close shuts down the CC-Switch DB and internal loopback bridges cleanly.
func (b *ExecutorBridge) Close() error {
	if b == nil {
		return nil
	}
	var errs []error
	if b.Proxy != nil {
		errs = append(errs, b.Proxy.Close())
	}
	if b.PeerMCP != nil {
		errs = append(errs, b.PeerMCP.Close())
	}
	if b.CCSwitch != nil {
		errs = append(errs, b.CCSwitch.Close())
	}
	return errors.Join(errs...)
}

// SetLoopbackOrigin updates the base origin (e.g. "http://127.0.0.1:8080") for
// both the zero-secret credential proxy and the peer-critic MCP bridge.
func (b *ExecutorBridge) SetLoopbackOrigin(origin string) {
	if b == nil {
		return
	}
	if b.Proxy != nil {
		b.Proxy.SetBaseOrigin(origin)
	}
	if b.PeerMCP != nil {
		b.PeerMCP.SetBaseOrigin(origin)
	}
}

// HasConfiguredRoute reports whether a given role has an active configured CC-Switch profile
// and ready built-in CLI engine (or MockRuntime in tests).
func (b *ExecutorBridge) HasConfiguredRoute(ctx context.Context, projectID string, role executor.Role) bool {
	if b == nil {
		return false
	}
	if b.MockRuntime != nil {
		return true
	}
	cfg, err := b.ResolveDispatch(ctx, executor.TaskSpec{ProjectID: projectID, Role: role})
	if err != nil {
		return false
	}
	if cfg.Engine == executor.EngineClaudeCLI {
		return b.Locator.ResolveClaudeCLI().Ready
	}
	if cfg.Engine == executor.EngineCodexCLI {
		return b.Locator.ResolveCodexCLI().Ready
	}
	return false
}

func (b *ExecutorBridge) cliReadyForApp(appType string) (executor.EngineKind, bool) {
	if appType == ccswitch.AppCodex {
		return executor.EngineCodexCLI, b.MockRuntime != nil || b.Locator.ResolveCodexCLI().Ready
	}
	return executor.EngineClaudeCLI, b.MockRuntime != nil || b.Locator.ResolveClaudeCLI().Ready
}

// ResolveRoleModel returns the effective model identifier bound to role for a project.
func (b *ExecutorBridge) ResolveRoleModel(ctx context.Context, projectID string, role executor.Role) (engine executor.EngineKind, profileID string, model string, ok bool) {
	if b == nil {
		return "", "", "", false
	}
	cfg, err := b.ResolveDispatch(ctx, executor.TaskSpec{ProjectID: projectID, Role: role})
	if err == nil && cfg.Model != "" {
		return cfg.Engine, cfg.ProfileID, cfg.Model, true
	}
	if b.MockRuntime != nil {
		return executor.EngineCodexCLI, "mock", "mock-cli", true
	}
	return "", "", "", false
}

// ResolveDispatch resolves role routing (including Beast Mode deep_execute escalation),
// resolves CC-Switch credentials, enforces heterogeneous adversarial review checks, and
// constructs the transient home projector callback.
func (b *ExecutorBridge) ResolveDispatch(ctx context.Context, spec executor.TaskSpec) (executor.DispatchConfig, error) {
	routes, err := b.Store.listEffectiveRoutes(ctx, spec.ProjectID)
	if err != nil {
		return executor.DispatchConfig{}, err
	}
	byRole := make(map[executor.Role]ccswitch.RoleRoute, len(routes))
	for _, r := range routes {
		byRole[r.Role] = r
	}

	effectiveRole := spec.Role
	if effectiveRole == "" {
		effectiveRole = executor.RoleWorkflowExecute
	}
	route := byRole[effectiveRole]
	// Beast Mode complexity escalation (§4.5): use deep_execute override slot when configured.
	if spec.ComplexityTier == executor.ComplexityDeepExecute {
		if deep, ok := byRole[executor.RoleDeepExecute]; ok && strings.TrimSpace(deep.ProfileID) != "" {
			route = deep
		} else if route.MaxTurns < 20 {
			route.MaxTurns = 20
		}
	}
	if route.Role == "" {
		route = ccswitch.DefaultRoutes()[0]
	}

	profileID := strings.TrimSpace(spec.ProfileOverride)
	if profileID == "" {
		profileID = strings.TrimSpace(route.ProfileID)
	}
	preferApp := ""
	switch route.Engine {
	case executor.EngineClaudeCLI:
		preferApp = ccswitch.AppClaude
	case executor.EngineCodexCLI:
		preferApp = ccswitch.AppCodex
	}

	resolved, err := b.CCSwitch.ResolveProfile(ctx, profileID, preferApp)
	if err != nil || !resolved.Configured {
		// Fall back first to a configured profile matching preferApp (with ready CLI),
		// then to any configured profile whose built-in CLI is ready so a single configured
		// Claude or Codex profile smoothly powers all roles without silent 503s.
		if all, listErr := b.CCSwitch.ListProfiles(ctx); listErr == nil {
			var crossFallback *ccswitch.ResolvedProfile
			foundSame := false
			for _, p := range all {
				if !p.Configured || p.AuthMode == ccswitch.AuthModeOAuth && !b.hasIsolatedOAuthCred(p.AppType) {
					continue
				}
				_, cliOK := b.cliReadyForApp(p.AppType)
				if !cliOK {
					continue
				}
				r, rErr := b.CCSwitch.ResolveProfile(ctx, p.ID, p.AppType)
				if rErr != nil {
					continue
				}
				if preferApp == "" || p.AppType == preferApp {
					resolved = r
					err = nil
					foundSame = true
					break
				}
				if crossFallback == nil {
					copyR := r
					crossFallback = &copyR
				}
			}
			if !foundSame && crossFallback != nil {
				resolved = *crossFallback
				err = nil
			}
		}
	}
	if err != nil {
		return executor.DispatchConfig{}, fmt.Errorf("未找到可用的 CC-Switch 供应商档案（角色 %s，档案 %q），请先在模型连接控制台中配置密钥或一键导入本机档案", effectiveRole, profileID)
	}
	if !resolved.Configured {
		return executor.DispatchConfig{}, fmt.Errorf("CC-Switch 档案「%s」尚未填写 API Key 或配置登录态", resolved.Name)
	}

	// Enforce built-in dual CLI execution (never fall back to legacy direct-http):
	// align engine with the resolved profile's CLI type (claude-cli vs codex-cli).
	effectiveEngine := route.Engine
	if resolved.AppType == ccswitch.AppCodex {
		effectiveEngine = executor.EngineCodexCLI
	} else {
		effectiveEngine = executor.EngineClaudeCLI
	}

	// Adversarial check for blind_review (§4.3).
	advStatus := executor.AdversarialNA
	if spec.Role == executor.RoleBlindReview && strings.TrimSpace(spec.ForbidModelID) != "" {
		verdict := ccswitch.CheckAdversarial(spec.ForbidModelID, resolved.Model, spec.WaiveAdversarial)
		advStatus = verdict.Status
		if !verdict.Allowed {
			return executor.DispatchConfig{}, fmt.Errorf("%w: %s", executor.ErrSameModelBlocked, verdict.WarningMessage)
		}
	}

	return executor.DispatchConfig{
		Engine:            effectiveEngine,
		ProfileID:         resolved.ID,
		Model:             resolved.Model,
		AppType:           resolved.AppType,
		AuthMode:          resolved.AuthMode,
		BaseURL:           resolved.BaseURL,
		APIKey:            resolved.APIKey,
		ExtraHeaders:      resolved.ExtraHeaders,
		WireAPI:           resolved.WireAPI,
		MaxTurns:          route.MaxTurns,
		AllowWebSearch:    route.AllowWebSearch,
		EnablePeerMCP:     route.EnablePeerMCP,
		AdversarialStatus: advStatus,
		MaxProxyRequests:  max(route.MaxTurns*4, 40),
		OnDispatch: func(dCtx context.Context) error {
			if spec.ProjectID == "" {
				return nil
			}
			if spec.Role == executor.RoleConversation {
				return b.Store.recordModelDispatch(dCtx, spec.ProjectID, "", spec.RunID)
			}
			taskID := spec.RunID
			if idx := strings.Index(taskID, "_r"); idx > 0 {
				taskID = taskID[:idx]
			}
			return b.Store.recordModelDispatch(dCtx, spec.ProjectID, taskID, "")
		},
		ProjectHome: func(runDir, proxyBaseURL, proxySecret, peerMCPURL string, allowWebSearch bool) (map[string]string, func() error, error) {
			proj, pErr := ccswitch.ProjectTransientHome(ccswitch.ProjectionOptions{
				RunDir:          runDir,
				Profile:         resolved,
				ProxyBaseURL:    proxyBaseURL,
				ProxyAuthSecret: proxySecret,
				PeerMCPURL:      peerMCPURL,
				AllowWebSearch:  allowWebSearch,
				ProvenaHomesDir: b.CCSwitch.HomesDir(),
			})
			if pErr != nil {
				return nil, nil, pErr
			}
			return proj.EnvVars, proj.Cleanup, nil
		},
	}, nil
}

// StageProjectContext populates WorkspaceFiles, ReadOnlyMaterials (PII-masked CSV/TSV),
// BlackboardJSON, and VerifiedSourcesJSON onto spec from Store.
func (b *ExecutorBridge) StageProjectContext(ctx context.Context, projectID string, spec *executor.TaskSpec) {
	if b == nil || b.Store == nil || projectID == "" {
		return
	}
	// 1. Blackboard snapshot.
	if len(spec.BlackboardJSON) == 0 {
		if _, raw, _, err := b.Store.loadProjectBlackboard(ctx, projectID); err == nil && len(raw) > 0 {
			spec.BlackboardJSON = raw
		}
	}
	// 2. Verified sources manifest.
	if len(spec.VerifiedSourcesJSON) == 0 {
		if citations, err := b.Store.listCitations(ctx, projectID, 0, 80); err == nil && len(citations) > 0 {
			sources := make([]reviewSource, 0, len(citations))
			for _, c := range citations {
				sources = append(sources, reviewSource{
					Key: citationKey(c.DOI), DOI: c.DOI, Title: c.Title,
					Journal: c.Journal, Year: c.Year, Language: c.Language,
					Excerpt: excerptRunes(c.Abstract, 360), CheckedAt: c.VerifiedAt,
				})
			}
			if raw, err := json.MarshalIndent(sources, "", "  "); err == nil {
				spec.VerifiedSourcesJSON = raw
			}
		}
	}
	// 3. Workspace files snapshot (capped to 40 latest files <= 512 KiB each).
	if len(spec.WorkspaceFiles) == 0 {
		if files, err := b.Store.listWorkspaceFiles(ctx, projectID, "", "", "", 0, 40); err == nil {
			for _, f := range files {
				if f.Size > 512<<10 {
					continue
				}
				if doc, rErr := b.Store.readWorkspaceDocument(f); rErr == nil {
					spec.WorkspaceFiles = append(spec.WorkspaceFiles, executor.VersionedFile{
						Path:      f.Path,
						VersionID: f.VersionID,
						SHA256:    f.SHA256,
						Content:   doc.Content,
					})
				}
			}
		}
	}
	// 4. Project materials (0444 hardlink, with CSV/TSV PII masking per §5.3).
	if len(spec.ReadOnlyMaterials) == 0 {
		if mats, err := b.Store.listMaterials(ctx, projectID, "", 0, 40); err == nil {
			for _, m := range mats {
				objPath := filepath.Join(b.Store.objectsDir, m.SHA256)
				if _, statErr := os.Stat(objPath); statErr != nil {
					continue
				}
				if isTableMaterialName(m.Name) && m.Size <= 4<<20 {
					if raw, rErr := os.ReadFile(objPath); rErr == nil {
						masked, _ := maskPIIText(string(raw))
						spec.ReadOnlyMaterials = append(spec.ReadOnlyMaterials, executor.MaterialMount{
							Name:      m.Name,
							Content:   []byte(masked),
							PIIMasked: true,
						})
						continue
					}
				}
				spec.ReadOnlyMaterials = append(spec.ReadOnlyMaterials, executor.MaterialMount{
					Name:       m.Name,
					SourcePath: objPath,
				})
			}
		}
	}
}

// RunTaskWithGate executes a TaskSpec end-to-end with live SSE trace streaming,
// 3-source 2/3 citation verification & auto-ingest, blackboard drift check,
// lessons-learned recording on repair, and immutable executor_runs audit storage.
func (b *ExecutorBridge) RunTaskWithGate(ctx context.Context, spec executor.TaskSpec, extraGate executor.GateCheckFunc) (executor.ExecResult, error) {
	if spec.RunID == "" {
		spec.RunID = rand.Text()
	}
	b.StageProjectContext(ctx, spec.ProjectID, &spec)

	var (
		mu              sync.Mutex
		collectedEvents []executor.ExecEvent
		verifiedNewDOIs int
	)
	onEvent := func(ev executor.ExecEvent) {
		if observe := inference.OutputTokenObserver(ctx); observe != nil && ev.Usage != nil && ev.Usage.NumTurns == 1 {
			observe(ev.Usage.OutputTokens)
		}
		mu.Lock()
		collectedEvents = append(collectedEvents, ev)
		mu.Unlock()
		if b.Traces != nil {
			b.Traces.Publish(spec.ProjectID, spec.RunID, ev)
		}
	}

	if b.MockRuntime != nil {
		res, err := b.MockRuntime.Run(ctx, spec, onEvent)
		gateStatus := "passed"
		if err != nil {
			gateStatus = "failed"
		}
		_ = b.Store.saveExecutorRun(ctx, ExecutorRunRecord{
			RunID:             spec.RunID,
			ProjectID:         spec.ProjectID,
			TaskID:            spec.RunID,
			Role:              spec.Role,
			ComplexityTier:    spec.ComplexityTier,
			Engine:            res.Engine,
			ProfileID:         res.ProfileID,
			ResolvedModel:     res.ResolvedModel,
			AdversarialStatus: res.AdversarialStatus,
			PeerMCPCalls:      res.PeerMCPCalls,
			SessionID:         res.SessionID,
			NumTurns:          res.Usage.NumTurns,
			RepairAttempts:    res.RepairAttempts,
			VerifiedNewDOIs:   verifiedNewDOIs,
			InputTokens:       res.Usage.InputTokens,
			CachedTokens:      res.Usage.CachedTokens,
			OutputTokens:      res.Usage.OutputTokens,
			DurationMs:        res.Usage.DurationMs,
			GateStatus:        gateStatus,
			Events:            collectedEvents,
		})
		return res, err
	}

	var repairReasons []string
	combinedGate := func(gCtx context.Context, staged *executor.StagedSandbox, res *executor.ExecResult) (string, error) {
		var issues []string

		// Gate A: 3-source 2/3 Quorum verification + abstract-claim check for newly discovered citations (§5.3).
		if b.Quorum != nil && len(res.DiscoveredCitations) > 0 {
			for _, dc := range res.DiscoveredCitations {
				qr, qErr := b.Quorum.VerifyCandidate(gCtx, literature.Candidate{
					DOI:          dc.DOI,
					ArXivID:      dc.ArXivID,
					Title:        dc.Title,
					Authors:      dc.Authors,
					Year:         dc.Year,
					ClaimContext: dc.ClaimContext,
				})
				if qErr != nil || !qr.Verified {
					reason := qr.Reason
					if reason == "" && qErr != nil {
						reason = qErr.Error()
					}
					issues = append(issues, fmt.Sprintf("新发现文献验真未通过（%s / %s）：%s。请重新联网检索核实真实 DOI/arXiv 或删除该未核实引用改标「待补」。", dc.DOI, dc.ArXivID, reason))
					continue
				}
				if _, created, saveErr := b.Store.saveCitation(gCtx, spec.ProjectID, qr.Work); saveErr == nil && created {
					verifiedNewDOIs++
				}
			}
		}

		// Gate B: Shared Manuscript Blackboard consistency check + patch merge (§5.6).
		if spec.ProjectID != "" && res.Deliverable != "" {
			bb, _, _, bbErr := b.Store.loadProjectBlackboard(gCtx, spec.ProjectID)
			if bbErr == nil {
				if len(res.BlackboardPatchJSON) > 0 {
					merged, mergeErr := mergeBlackboardPatch(bb, res.BlackboardPatchJSON)
					if mergeErr != nil {
						issues = append(issues, mergeErr.Error())
					} else {
						bb = merged
						_, _ = b.Store.saveProjectBlackboard(gCtx, spec.ProjectID, merged)
					}
				}
				for _, d := range checkBlackboardDrift(res.Deliverable, bb, "draft") {
					if d.Severity == "error" || d.Rule == "blackboard_notation_drift" || d.Rule == "blackboard_metric_drift" {
						issues = append(issues, d.Message)
					}
				}
			}
		}

		// Gate C: Caller-specific deterministic gate (e.g. workflow citation check, review JSON schema, FAROS prose-only guard).
		if extraGate != nil {
			prompt, gErr := extraGate(gCtx, staged, res)
			if gErr != nil {
				if strings.TrimSpace(prompt) != "" {
					issues = append(issues, prompt)
				} else {
					issues = append(issues, gErr.Error())
				}
			}
		}

		if len(issues) > 0 {
			joined := "门禁校验未通过，请针对以下精确问题进行最小修补后重新输出 out/deliverable.md：\n- " + strings.Join(issues, "\n- ")
			repairReasons = append(repairReasons, strings.Join(issues, "; "))
			return joined, errors.New(issues[0])
		}
		return "", nil
	}

	res, err := b.Coordinator.RunWithGate(ctx, spec, onEvent, combinedGate)

	saveCtx, stopSave := context.WithTimeout(context.Background(), taskDBLimit)
	defer stopSave()

	gateStatus := "passed"
	if err != nil {
		gateStatus = "failed"
	} else if res.RepairAttempts > 0 {
		gateStatus = "repaired_pass"
		// Record solved repair into project-scoped lessons-learned.md (§4.5).
		if spec.ProjectID != "" && len(repairReasons) > 0 {
			_ = b.Store.recordProjectLesson(saveCtx, spec.ProjectID, LessonEntry{
				Step:    string(spec.Role),
				Trigger: repairReasons[0],
				Fix:     fmt.Sprintf("经 %d 次 --resume 热修补通过确定性门禁", res.RepairAttempts),
			})
		}
	}

	// Persist immutable audit receipt in executor_runs (using detached saveCtx so timeouts still leave a trace).
	_ = b.Store.saveExecutorRun(saveCtx, ExecutorRunRecord{
		RunID:             spec.RunID,
		ProjectID:         spec.ProjectID,
		TaskID:            spec.RunID,
		Role:              spec.Role,
		ComplexityTier:    res.ComplexityTier,
		Engine:            res.Engine,
		ProfileID:         res.ProfileID,
		ResolvedModel:     res.ResolvedModel,
		AdversarialStatus: res.AdversarialStatus,
		PeerMCPCalls:      res.PeerMCPCalls,
		SessionID:         res.SessionID,
		NumTurns:          res.Usage.NumTurns,
		RepairAttempts:    res.RepairAttempts,
		VerifiedNewDOIs:   verifiedNewDOIs,
		InputTokens:       res.Usage.InputTokens,
		CachedTokens:      res.Usage.CachedTokens,
		OutputTokens:      res.Usage.OutputTokens,
		DurationMs:        res.Usage.DurationMs,
		GateStatus:        gateStatus,
		Events:            collectedEvents,
	})
	return res, err
}

func discoverAgentsDir() string {
	candidates := []string{}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, ".agents"))
		candidates = append(candidates, filepath.Join(wd, "..", "..", ".agents"))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".agents"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return ""
}

// taskTraceHub buffers recent normalized CLI events per task and fans them out to live SSE subscribers.
type taskTraceHub struct {
	mu      sync.RWMutex
	history map[string][]executor.ExecEvent
	subs    map[string]map[chan executor.ExecEvent]struct{}
}

func newTaskTraceHub() *taskTraceHub {
	return &taskTraceHub{
		history: map[string][]executor.ExecEvent{},
		subs:    map[string]map[chan executor.ExecEvent]struct{}{},
	}
}

func traceKey(projectID, taskID string) string { return projectID + "::" + taskID }

func (h *taskTraceHub) Publish(projectID, taskID string, ev executor.ExecEvent) {
	key := traceKey(projectID, taskID)
	h.mu.Lock()
	buf := append(h.history[key], ev)
	if len(buf) > 400 {
		buf = buf[len(buf)-400:]
	}
	h.history[key] = buf
	for ch := range h.subs[key] {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.Unlock()
}

func (h *taskTraceHub) Subscribe(projectID, taskID string) (backlog []executor.ExecEvent, ch chan executor.ExecEvent, unsub func()) {
	key := traceKey(projectID, taskID)
	ch = make(chan executor.ExecEvent, 64)
	h.mu.Lock()
	backlog = append([]executor.ExecEvent(nil), h.history[key]...)
	if h.subs[key] == nil {
		h.subs[key] = map[chan executor.ExecEvent]struct{}{}
	}
	h.subs[key][ch] = struct{}{}
	h.mu.Unlock()
	unsub = func() {
		h.mu.Lock()
		delete(h.subs[key], ch)
		if len(h.subs[key]) == 0 {
			delete(h.subs, key)
		}
		h.mu.Unlock()
	}
	return backlog, ch, unsub
}

func (b *ExecutorBridge) hasIsolatedOAuthCred(appType string) bool {
	if b == nil || b.CCSwitch == nil {
		return false
	}
	homes := b.CCSwitch.HomesDir()
	if homes == "" {
		return false
	}
	var credPath string
	if appType == ccswitch.AppCodex {
		credPath = filepath.Join(homes, "codex", "auth.json")
	} else {
		credPath = filepath.Join(homes, "claude", ".credentials.json")
	}
	info, err := os.Stat(credPath)
	return err == nil && !info.IsDir() && info.Size() > 2
}

type executorCtxKey struct{}

type executorCallContext struct {
	bridge    *ExecutorBridge
	projectID string
	runID     string
	role      executor.Role
	sandbox   executor.SandboxPolicy
}

func withExecutorContext(ctx context.Context, bridge *ExecutorBridge, projectID, runID string, role executor.Role, sandbox executor.SandboxPolicy) context.Context {
	if bridge == nil {
		return ctx
	}
	return context.WithValue(ctx, executorCtxKey{}, executorCallContext{
		bridge:    bridge,
		projectID: projectID,
		runID:     runID,
		role:      role,
		sandbox:   sandbox,
	})
}

func executorContextFrom(ctx context.Context) (executorCallContext, bool) {
	v, ok := ctx.Value(executorCtxKey{}).(executorCallContext)
	return v, ok && v.bridge != nil
}
