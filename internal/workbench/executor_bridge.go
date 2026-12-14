package workbench

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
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
	MockRuntime   executor.Runtime         // Optional test override; nil in production
	AuditPython   func() (string, bool)    // Optional test override for check_manuscript.py interpreter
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

type roleReadiness struct {
	AppType           string              `json:"appType,omitempty"`
	ProfileID         string              `json:"profileId,omitempty"`
	Prerequisites     []string            `json:"prerequisites"`
	Dispatchable      bool                `json:"dispatchable"`
	Verification      string              `json:"verification"`
	ResolvedProfileID string              `json:"resolvedProfileId,omitempty"`
	Engine            executor.EngineKind `json:"engine,omitempty"`
	Model             string              `json:"model,omitempty"`
}

func isDefaultPlaceholderProfileID(profileID string) bool {
	switch strings.TrimSpace(profileID) {
	case "", "anthropic-official", "openai-official":
		return true
	default:
		return false
	}
}

func (b *ExecutorBridge) evaluateProfileReadiness(p ccswitch.Profile) roleReadiness {
	engine, cliOK := b.cliReadyForApp(p.AppType)
	prereqs := make([]string, 0, 2)
	verification := "unchecked"
	if p.AuthMode == ccswitch.AuthModeOAuth {
		if b.hasIsolatedOAuthCred(p.AppType) {
			verification = "local_only"
		} else {
			prereqs = append(prereqs, "missing_login")
		}
	} else {
		if !p.HasAPIKey {
			prereqs = append(prereqs, "missing_key")
		} else if !p.Configured {
			prereqs = append(prereqs, "missing_profile")
		}
	}
	if !cliOK {
		prereqs = append(prereqs, "missing_cli")
	}
	return roleReadiness{
		AppType:           p.AppType,
		ProfileID:         p.ID,
		Prerequisites:     prereqs,
		Dispatchable:      len(prereqs) == 0,
		Verification:      verification,
		ResolvedProfileID: p.ID,
		Engine:            engine,
		Model:             p.Model,
	}
}

func profileCredentialsReady(eval roleReadiness) bool {
	return !slices.Contains(eval.Prerequisites, "missing_profile") &&
		!slices.Contains(eval.Prerequisites, "missing_key") &&
		!slices.Contains(eval.Prerequisites, "missing_login")
}

func (b *ExecutorBridge) resolveCandidate(ctx context.Context, spec executor.TaskSpec) (ccswitch.ResolvedProfile, ccswitch.RoleRoute, roleReadiness, error) {
	if b == nil || b.Store == nil || b.CCSwitch == nil {
		return ccswitch.ResolvedProfile{}, ccswitch.RoleRoute{}, roleReadiness{
			Prerequisites: []string{"missing_profile"},
			Verification:  "unchecked",
		}, errors.New("执行器尚未初始化")
	}
	routes, err := b.Store.listEffectiveRoutes(ctx, spec.ProjectID)
	if err != nil {
		return ccswitch.ResolvedProfile{}, ccswitch.RoleRoute{}, roleReadiness{
			Prerequisites: []string{"missing_profile"},
			Verification:  "unchecked",
		}, err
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
	if effectiveRole == executor.RoleDeepExecute && strings.TrimSpace(route.ProfileID) == "" {
		if primary, ok := byRole[executor.RoleWorkflowExecute]; ok {
			maxTurns := max(route.MaxTurns, 20)
			route = primary
			route.Role = executor.RoleDeepExecute
			route.MaxTurns = maxTurns
		}
	}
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

	explicitOverride := strings.TrimSpace(spec.ProfileOverride)
	profileID := explicitOverride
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

	primaryResolved, primaryErr := b.CCSwitch.ResolveProfile(ctx, profileID, preferApp)
	var primaryEval roleReadiness
	if primaryErr == nil {
		primaryEval = b.evaluateProfileReadiness(primaryResolved.Profile)
		if primaryEval.Dispatchable {
			return primaryResolved, route, primaryEval, nil
		}
	} else {
		_, cliOK := b.cliReadyForApp(preferApp)
		prereqs := []string{"missing_profile"}
		if !cliOK {
			prereqs = append(prereqs, "missing_cli")
		}
		eng := route.Engine
		if eng == "" {
			eng = executor.EngineClaudeCLI
		}
		primaryEval = roleReadiness{
			Prerequisites: prereqs,
			Dispatchable:  false,
			Verification:  "unchecked",
			Engine:        eng,
		}
	}

	// Only auto-fallback when no explicit per-task override was supplied AND the route
	// still points to an unconfigured default placeholder (or empty auto slot).
	allowFallback := explicitOverride == "" &&
		(primaryErr != nil || (!profileCredentialsReady(primaryEval) && isDefaultPlaceholderProfileID(profileID)))

	if allowFallback {
		if all, listErr := b.CCSwitch.ListProfiles(ctx); listErr == nil {
			var crossFallback *ccswitch.ResolvedProfile
			var crossEval roleReadiness
			for _, p := range all {
				eval := b.evaluateProfileReadiness(p)
				if !eval.Dispatchable {
					continue
				}
				r, rErr := b.CCSwitch.ResolveProfile(ctx, p.ID, p.AppType)
				if rErr != nil {
					continue
				}
				if preferApp == "" || p.AppType == preferApp {
					return r, route, eval, nil
				}
				if crossFallback == nil {
					copyR := r
					crossFallback = &copyR
					crossEval = eval
				}
			}
			if crossFallback != nil {
				return *crossFallback, route, crossEval, nil
			}
		}
	}

	if primaryErr == nil {
		return primaryResolved, route, primaryEval, formatReadinessError(effectiveRole, primaryResolved.Name, primaryEval)
	}
	return ccswitch.ResolvedProfile{}, route, primaryEval, formatReadinessError(effectiveRole, profileID, primaryEval)
}

func formatReadinessError(role executor.Role, profileName string, eval roleReadiness) error {
	label := strings.TrimSpace(profileName)
	if label == "" {
		label = string(role)
	}
	switch {
	case slices.Contains(eval.Prerequisites, "missing_login"):
		return fmt.Errorf("CC-Switch OAuth 档案「%s」尚未检测到本地隔离登录态，请先完成登录或改用 API Key 档案", label)
	case slices.Contains(eval.Prerequisites, "missing_key"):
		return fmt.Errorf("CC-Switch 档案「%s」尚未填写 API Key，请先在模型连接控制台中配置密钥", label)
	case slices.Contains(eval.Prerequisites, "missing_profile"):
		return fmt.Errorf("未找到可用的 CC-Switch 供应商档案（角色 %s），请先在模型连接控制台中配置档案", role)
	case slices.Contains(eval.Prerequisites, "missing_cli"):
		return fmt.Errorf("当前选中的执行引擎（%s）未就绪，请先准备内置 CLI 运行组件", eval.Engine)
	default:
		return fmt.Errorf("角色 %s 当前无法调度", role)
	}
}

func (b *ExecutorBridge) roleReadiness(ctx context.Context, projectID string, role executor.Role) roleReadiness {
	if b == nil {
		return roleReadiness{
			Prerequisites: []string{"missing_profile"},
			Verification:  "unchecked",
		}
	}
	if b.MockRuntime != nil && (b.CCSwitch == nil || b.Store == nil) {
		return roleReadiness{
			Prerequisites:     []string{},
			Dispatchable:      true,
			Verification:      "local_only",
			ResolvedProfileID: "mock",
			Engine:            executor.EngineCodexCLI,
			Model:             "mock-cli",
		}
	}
	_, _, eval, _ := b.resolveCandidate(ctx, executor.TaskSpec{ProjectID: projectID, Role: role})
	if !eval.Dispatchable && b.MockRuntime != nil {
		return roleReadiness{
			Prerequisites:     []string{},
			Dispatchable:      true,
			Verification:      "local_only",
			ResolvedProfileID: "mock",
			Engine:            executor.EngineCodexCLI,
			Model:             "mock-cli",
		}
	}
	return eval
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
	return b.roleReadiness(ctx, projectID, role).Dispatchable
}

func (b *ExecutorBridge) cliReadyForApp(appType string) (executor.EngineKind, bool) {
	if appType == ccswitch.AppCodex {
		return executor.EngineCodexCLI, b.MockRuntime != nil || (b.Locator != nil && b.Locator.ResolveCodexCLI().Ready)
	}
	return executor.EngineClaudeCLI, b.MockRuntime != nil || (b.Locator != nil && b.Locator.ResolveClaudeCLI().Ready)
}

// ResolveRoleModel returns the effective model identifier bound to role for a project.
func (b *ExecutorBridge) ResolveRoleModel(ctx context.Context, projectID string, role executor.Role) (engine executor.EngineKind, profileID string, model string, ok bool) {
	if b == nil {
		return "", "", "", false
	}
	resolved, _, eval, _ := b.resolveCandidate(ctx, executor.TaskSpec{ProjectID: projectID, Role: role})
	if profileCredentialsReady(eval) && resolved.Model != "" {
		return eval.Engine, resolved.ID, resolved.Model, true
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
	resolved, route, eval, err := b.resolveCandidate(ctx, spec)
	if err != nil || !eval.Dispatchable {
		if err != nil {
			return executor.DispatchConfig{}, err
		}
		return executor.DispatchConfig{}, formatReadinessError(spec.Role, resolved.Name, eval)
	}

	effectiveEngine := eval.Engine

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
		AllowWebSearch:    route.AllowWebSearch && spec.AllowWebSearch,
		EnablePeerMCP:     route.EnablePeerMCP && spec.EnablePeerMCP,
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
	if b == nil || b.Store == nil || projectID == "" || spec.ExplicitScope {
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
// deterministic citation and blackboard screening, lessons-learned recording on repair,
// and immutable executor_runs audit storage. Non-workflow callers never mutate formal
// project literature or blackboard records.
func (b *ExecutorBridge) RunTaskWithGate(ctx context.Context, spec executor.TaskSpec, extraGate executor.GateCheckFunc) (executor.ExecResult, error) {
	res, _, err := b.runWorkflowTaskWithGate(ctx, spec, workflowGateOptions{}, extraGate)
	return res, err
}

func (b *ExecutorBridge) runWorkflowTaskWithGate(
	ctx context.Context,
	spec executor.TaskSpec,
	opts workflowGateOptions,
	extraGate executor.GateCheckFunc,
) (executor.ExecResult, *workflowCandidate, error) {
	if spec.RunID == "" {
		spec.RunID = rand.Text()
	}
	var (
		stagedBB    = emptyBlackboard()
		stagedBBSHA string
		hasStagedBB bool
	)
	if b.Store != nil && spec.ProjectID != "" {
		if bb, raw, sha, bbErr := b.Store.loadProjectBlackboard(ctx, spec.ProjectID); bbErr == nil {
			stagedBB = bb
			stagedBBSHA = sha
			hasStagedBB = true
			if !spec.ExplicitScope && len(spec.BlackboardJSON) == 0 && len(raw) > 0 {
				spec.BlackboardJSON = raw
			}
		}
	}
	b.StageProjectContext(ctx, spec.ProjectID, &spec)

	var (
		mu              sync.Mutex
		collectedEvents []executor.ExecEvent
		verifiedNewDOIs int
	)
	onEvent := func(ev executor.ExecEvent) {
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
		recordTaskUsage(ctx, res.Usage)
		return res, nil, err
	}

	var (
		repairReasons []string
		acceptedCand  *workflowCandidate
	)
	combinedGate := func(gCtx context.Context, staged *executor.StagedSandbox, res *executor.ExecResult) (string, error) {
		var issues []string
		attemptCand := &workflowCandidate{}
		acceptedCand = nil

		// Gate A: 3-source 2/3 Quorum verification + actual manuscript sentence-to-abstract screening (§5.3).
		var existingCitations []Citation
		if b.Store != nil && spec.ProjectID != "" {
			existingCitations, _ = b.Store.listCitations(gCtx, spec.ProjectID, 0, -1)
		}
		verifiedWorks, citeChecks, citeIssues := b.evaluateAttemptCitations(gCtx, res.Deliverable, res.DiscoveredCitations, existingCitations)
		attemptCand.citationChecks = citeChecks
		if len(citeIssues) > 0 {
			issues = append(issues, citeIssues...)
		} else {
			attemptCand.works = verifiedWorks
		}

		// Gate B: Shared Manuscript Blackboard consistency check + in-memory patch merge (§5.6)
		// anchored to the blackboard snapshot staged into the sandbox at step start.
		activeBB := stagedBB
		if hasStagedBB && res.Deliverable != "" {
			if len(res.BlackboardPatchJSON) > 0 {
				merged, mergeErr := mergeBlackboardPatch(stagedBB, res.BlackboardPatchJSON)
				if mergeErr != nil {
					issues = append(issues, mergeErr.Error())
				} else {
					activeBB = merged
					mergedCopy := merged
					attemptCand.baseBlackboardSHA = stagedBBSHA
					attemptCand.blackboard = &mergedCopy
					attemptCand.blackboardPatch = append([]byte(nil), res.BlackboardPatchJSON...)
				}
			}
			for _, d := range checkBlackboardDrift(res.Deliverable, activeBB, "draft") {
				if d.Severity == "error" || d.Rule == "blackboard_notation_drift" || d.Rule == "blackboard_metric_drift" {
					issues = append(issues, d.Message)
				}
			}
		}

		// Full citation whitelist across frozen run sources, all project citations (uncapped), and current verified candidates.
		allowedSources := expandAllowedCitationSources(opts.frozenSources, existingCitations, attemptCand.works)
		if opts.usesLiterature {
			if invalid := checkWorkflowCitations(res.Deliverable, allowedSources, opts.requireCitation); invalid != nil {
				issues = append(issues, invalid.Error()+" 请在 out/deliverable.md 中仅使用已核验清单中的 [@ref-...] 键，或将未核实文献写入 out/discovered-citations.json 接受三库验真，否则改标「待补」。")
			}
		}

		// Gate C: Caller-specific deterministic gate.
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

		// Gate D: Host original check_manuscript.py verification for applicable manuscript steps.
		if opts.auditManuscript && res.Deliverable != "" {
			issues = append(issues, b.runHostManuscriptAudit(gCtx, spec.ProjectID, staged, res, allowedSources, activeBB)...)
		}

		existingSet := make(map[string]bool, len(existingCitations))
		for _, c := range existingCitations {
			existingSet[c.DOI] = true
		}
		newCount := 0
		for _, w := range attemptCand.works {
			if !existingSet[w.DOI] {
				newCount++
			}
		}
		verifiedNewDOIs = newCount

		if len(issues) > 0 {
			joined := "门禁校验未通过，请针对以下精确问题进行最小修补后重新输出 out/deliverable.md：\n- " + strings.Join(issues, "\n- ")
			repairReasons = append(repairReasons, strings.Join(issues, "; "))
			return joined, errors.New(issues[0])
		}

		if opts.allowPublish && !attemptCand.isEmpty() {
			acceptedCand = attemptCand
		}
		return "", nil
	}

	res, err := b.Coordinator.RunWithGate(ctx, spec, onEvent, combinedGate)
	if err != nil {
		acceptedCand = nil
	}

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
	recordTaskUsage(ctx, res.Usage)
	return res, acceptedCand, err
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
	return b.CCSwitch.HasIsolatedOAuthCred(appType)
}

type executorCtxKey struct{}

type executorCallContext struct {
	bridge        *ExecutorBridge
	projectID     string
	runID         string
	role          executor.Role
	sandbox       executor.SandboxPolicy
	explicitScope bool
}

func withExecutorContext(ctx context.Context, bridge *ExecutorBridge, projectID, runID string, role executor.Role, sandbox executor.SandboxPolicy) context.Context {
	return withExecutorContextWithScope(ctx, bridge, projectID, runID, role, sandbox, false)
}

func withExecutorContextWithScope(ctx context.Context, bridge *ExecutorBridge, projectID, runID string, role executor.Role, sandbox executor.SandboxPolicy, explicitScope bool) context.Context {
	if bridge == nil {
		return ctx
	}
	return context.WithValue(ctx, executorCtxKey{}, executorCallContext{
		bridge:        bridge,
		projectID:     projectID,
		runID:         runID,
		role:          role,
		sandbox:       sandbox,
		explicitScope: explicitScope,
	})
}

func executorContextFrom(ctx context.Context) (executorCallContext, bool) {
	v, ok := ctx.Value(executorCtxKey{}).(executorCallContext)
	return v, ok && v.bridge != nil
}

type workflowFrozenSpecCtxKey struct{}

func withWorkflowFrozenSpec(ctx context.Context, frozen *executor.TaskSpec) context.Context {
	if frozen == nil {
		return ctx
	}
	return context.WithValue(ctx, workflowFrozenSpecCtxKey{}, frozen)
}

func applyWorkflowFrozenSpecFromContext(ctx context.Context, dst *executor.TaskSpec) {
	if dst == nil {
		return
	}
	src, ok := ctx.Value(workflowFrozenSpecCtxKey{}).(*executor.TaskSpec)
	if !ok || src == nil {
		return
	}
	dst.ExplicitScope = src.ExplicitScope
	dst.AllowWebSearch = src.AllowWebSearch
	dst.EnablePeerMCP = src.EnablePeerMCP
	dst.WorkspaceFiles = src.WorkspaceFiles
	dst.ReadOnlyMaterials = src.ReadOnlyMaterials
	dst.BlackboardJSON = src.BlackboardJSON
	dst.VerifiedSourcesJSON = src.VerifiedSourcesJSON
}

type taskUsageCtxKey struct{}

type taskUsageTracker struct {
	mu              sync.Mutex
	maxSingleOutput int64
	reported        bool
}

func withTaskUsageTracker(ctx context.Context) (context.Context, *taskUsageTracker) {
	t := &taskUsageTracker{}
	return context.WithValue(ctx, taskUsageCtxKey{}, t), t
}

func recordTaskUsage(ctx context.Context, usage executor.UsageStats) {
	t, ok := ctx.Value(taskUsageCtxKey{}).(*taskUsageTracker)
	if !ok || t == nil {
		return
	}
	t.mu.Lock()
	if usage.OutputTokens > 0 || usage.InputTokens > 0 {
		t.reported = true
	}
	if usage.OutputTokens > t.maxSingleOutput {
		t.maxSingleOutput = usage.OutputTokens
	}
	t.mu.Unlock()
}

func (t *taskUsageTracker) snapshot() (maxSingleOutput int64, reported bool) {
	if t == nil {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.maxSingleOutput, t.reported
}
