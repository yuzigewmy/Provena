package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"research-agent/internal/ccswitch"
)

type RoleRoute struct {
	Engine         EngineKind
	AppType        string // ccswitch.AppClaude | ccswitch.AppCodex
	ProfileID      string
	ModelOverride  string
	MaxTurns       int
	AllowWebSearch bool
}

type RouteResolver func(ctx context.Context, projectID string, role Role, complexityTier string) (RoleRoute, error)

type RuntimeConfig struct {
	DataDir       string
	AgentsRoot    string
	RuntimeDir    string
	AllowHostCLI  bool
	CCSwitch      *ccswitch.Manager
	ResolveRoute  RouteResolver
	Adapters      []Adapter
}

type DefaultRuntime struct {
	dataDir      string
	agentsRoot   string
	locator      *Locator
	proxy        *CredentialProxy
	ccswitchMgr  *ccswitch.Manager
	resolveRoute RouteResolver

	mu       sync.RWMutex
	adapters map[EngineKind]Adapter
}

func NewRuntime(cfg RuntimeConfig) (*DefaultRuntime, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("executor data directory is required")
	}
	proxy, err := StartCredentialProxy()
	if err != nil {
		return nil, err
	}
	rt := &DefaultRuntime{
		dataDir:      cfg.DataDir,
		agentsRoot:   cfg.AgentsRoot,
		locator:      NewLocator(cfg.RuntimeDir, cfg.AllowHostCLI),
		proxy:        proxy,
		ccswitchMgr:  cfg.CCSwitch,
		resolveRoute: cfg.ResolveRoute,
		adapters:     make(map[EngineKind]Adapter),
	}
	for _, ad := range cfg.Adapters {
		if ad != nil {
			rt.RegisterAdapter(ad)
		}
	}
	return rt, nil
}

func (r *DefaultRuntime) RegisterAdapter(ad Adapter) {
	if r == nil || ad == nil {
		return
	}
	r.mu.Lock()
	r.adapters[ad.Kind()] = ad
	r.mu.Unlock()
}

func (r *DefaultRuntime) Locator() *Locator {
	if r == nil {
		return nil
	}
	return r.locator
}

func (r *DefaultRuntime) Proxy() *CredentialProxy {
	if r == nil {
		return nil
	}
	return r.proxy
}

func (r *DefaultRuntime) Close() error {
	if r == nil || r.proxy == nil {
		return nil
	}
	return r.proxy.Close()
}

func (r *DefaultRuntime) ProbeEngines(ctx context.Context) ([]EngineStatus, error) {
	if r == nil || r.locator == nil {
		return nil, errors.New("executor locator is not initialized")
	}
	return r.locator.ProbeAll(ctx)
}

func (r *DefaultRuntime) Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error) {
	start := time.Now()
	route, err := r.selectRoute(ctx, spec)
	if err != nil {
		return ExecResult{}, err
	}

	r.mu.RLock()
	adapter := r.adapters[route.Engine]
	r.mu.RUnlock()
	if adapter == nil {
		return ExecResult{}, fmt.Errorf("%w: %s", ErrAdapterUnavailable, route.Engine)
	}

	var resolvedProfile ccswitch.ResolvedProfile
	if r.ccswitchMgr != nil {
		resolvedProfile, err = r.ccswitchMgr.ResolveCredentials(ctx, route.AppType, route.ProfileID)
		if err != nil {
			return ExecResult{}, err
		}
	} else {
		resolvedProfile = ccswitch.ResolvedProfile{
			Profile: ccswitch.Profile{
				ID:         route.ProfileID,
				AppType:    route.AppType,
				AuthMode:   ccswitch.AuthModeAPIKey,
				BaseURL:    "http://127.0.0.1:9",
				Model:      route.ModelOverride,
				Configured: true,
			},
		}
	}

	// §4.3: When selection_edit is bound to an official OAuth login profile (no API key for direct-http),
	// transparently switch to a 1-turn no-tools CLI invocation if the corresponding CLI adapter is registered.
	if route.Engine == EngineDirectHTTP &&
		resolvedProfile.AuthMode == ccswitch.AuthModeOfficialLogin &&
		spec.Image == nil && spec.ImageGen == nil {
		fallbackEngine := EngineClaudeCLI
		if resolvedProfile.AppType == ccswitch.AppCodex {
			fallbackEngine = EngineCodexCLI
		}
		r.mu.RLock()
		fbAdapter := r.adapters[fallbackEngine]
		r.mu.RUnlock()
		if fbAdapter != nil {
			route.Engine = fallbackEngine
			adapter = fbAdapter
			spec.Sandbox = SandboxNoTools
			spec.MaxTurns = 1
		}
	}

	resolvedModel := strings.TrimSpace(spec.ModelOverride)
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(route.ModelOverride)
	}
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(resolvedProfile.Model)
	}

	// §4.3 Adversarial heterogeneity check: warn on same-model self-review unless explicitly waived.
	advStatus, err := EvaluateAdversarialPolicy(spec.Role, resolvedModel, spec.ForbidModelID, spec.WaiveAdversarial)
	if err != nil {
		return ExecResult{}, err
	}

	if spec.MaxTurns <= 0 {
		spec.MaxTurns = route.MaxTurns
	}

	// Materialize or reuse transient sandbox.
	sbx := spec.ExistingSandbox
	createdSandbox := false
	if sbx == nil {
		sbx, err = MaterializeSandbox(SandboxConfig{
			RunsRootDir: filepath.Join(r.dataDir, "runs"),
			AgentsRoot:  r.agentsRoot,
		}, spec)
		if err != nil {
			return ExecResult{}, err
		}
		createdSandbox = true
	}
	cleanupSandbox := createdSandbox && !spec.KeepSandbox
	defer func() {
		if cleanupSandbox {
			_ = sbx.Cleanup()
		}
	}()

	// Issue zero-secret loopback proxy lease for the duration of this execution.
	wallTimeout := spec.WallTimeout
	if wallTimeout <= 0 {
		wallTimeout = defaultWallTimeoutForRole(spec.Role, spec.ComplexityTier)
	}
	runCtx, cancelRun := context.WithTimeout(ctx, wallTimeout)
	defer cancelRun()

	var lease TokenLease
	if resolvedProfile.AuthMode != ccswitch.AuthModeOfficialLogin {
		lease, err = r.proxy.IssueLease(LeaseConfig{
			RunID:          spec.RunID,
			AppType:        resolvedProfile.AppType,
			UpstreamURL:    resolvedProfile.BaseURL,
			RealAPIKey:     resolvedProfile.APIKey,
			TTL:            wallTimeout + 2*time.Minute,
			BeforeDispatch: spec.BeforeDispatch,
		})
		if err != nil {
			return ExecResult{}, err
		}
		defer r.proxy.Revoke(lease.Token)
	}

	// Project isolated .claude-home or .codex-home inside sbx.RunDir.
	targetApp := route.AppType
	if targetApp == "" {
		if route.Engine == EngineCodexCLI {
			targetApp = ccswitch.AppCodex
		} else {
			targetApp = ccswitch.AppClaude
		}
	}

	var peerSession *PeerCriticSession
	var peerMCPURL string
	if spec.EnablePeerMCP && r.proxy != nil && (route.Engine == EngineClaudeCLI || route.Engine == EngineCodexCLI || route.Engine == EngineMock) {
		peerSession, err = r.startPeerCriticSession(sbx, spec, resolvedModel, wallTimeout+2*time.Minute, onEvent)
		if err != nil {
			return ExecResult{}, err
		}
		peerMCPURL = peerSession.EndpointURL
		defer peerSession.Close()
	}

	hostHome := ""
	if r.ccswitchMgr != nil {
		hostHome = r.ccswitchMgr.HostHomeDir()
	}
	projected, err := ccswitch.ProjectRunConfig(ccswitch.ProjectRequest{
		RunDir:         sbx.RunDir,
		TargetApp:      targetApp,
		Profile:        resolvedProfile,
		ProxyBaseURL:   lease.ProxyBaseURL,
		EphemeralToken: lease.EphemeralKey,
		ModelOverride:  resolvedModel,
		PeerMCPURL:     peerMCPURL,
		HostHomeDir:    hostHome,
	})
	if err != nil {
		return ExecResult{}, err
	}

	var extraPaths []string
	if r.locator != nil && r.locator.RuntimeDir() != "" {
		extraPaths = append(extraPaths,
			filepath.Join(r.locator.RuntimeDir(), ComponentNode),
			filepath.Join(r.locator.RuntimeDir(), ComponentNode, "bin"),
			filepath.Join(r.locator.RuntimeDir(), ComponentCodexCLI),
		)
	}
	subEnv := BuildSubprocessEnv(SubprocessEnvInput{
		ParentEnv:      os.Environ(),
		SandboxHomeDir: sbx.HomeDir,
		TempDir:        sbx.TempDir,
		ExtraPathDirs:  extraPaths,
		ProjectedVars:  projected.Env,
		DisableNetwork: !spec.AllowWebSearch,
	})

	inv := AdapterInvocation{
		Spec:           spec,
		Sandbox:        sbx,
		Locator:        r.locator,
		SubprocessEnv:  subEnv,
		ConfigDir:      projected.ConfigDir,
		MCPConfigPath:  projected.MCPConfigPath,
		ProxyBaseURL:   lease.ProxyBaseURL,
		EphemeralToken: lease.EphemeralKey,
		AppType:        targetApp,
		WireAPI:        resolvedProfile.WireAPI,
		ResolvedModel:  projected.ResolvedModel,
		ProfileID:      resolvedProfile.ID,
	}

	maxRepairs := resolveMaxRepairAttempts(route.Engine, spec)
	totalOut, outputs, repairAttempts, err := r.executeWithWarmGateRepair(runCtx, adapter, inv, maxRepairs, onEvent)
	if err != nil {
		return ExecResult{}, err
	}

	var peerCalls int
	if peerSession != nil {
		peerCalls = peerSession.Calls()
	}

	finalModel := strings.TrimSpace(totalOut.ResolvedModel)
	if finalModel == "" {
		finalModel = projected.ResolvedModel
	}
	res := ExecResult{
		RunID:             spec.RunID,
		Engine:            route.Engine,
		ProfileID:         resolvedProfile.ID,
		ResolvedModel:     finalModel,
		AdversarialStatus: advStatus,
		PeerMCPCalls:      peerCalls,
		SessionID:         totalOut.SessionID,
		NumTurns:          totalOut.NumTurns,
		RepairAttempts:    repairAttempts,
		InputTokens:       totalOut.InputTokens,
		CachedTokens:      totalOut.CachedTokens,
		OutputTokens:      totalOut.OutputTokens,
		DurationMs:        time.Since(start).Milliseconds(),
		FinalText:         totalOut.FinalText,
		GeneratedPNG:      totalOut.GeneratedPNG,
		Outputs:           outputs,
	}
	if spec.KeepSandbox {
		res.Sandbox = sbx
	}
	return res, nil
}

func resolveMaxRepairAttempts(engine EngineKind, spec TaskSpec) int {
	if spec.DisableWarmRepair || engine == EngineDirectHTTP {
		return 0
	}
	if spec.MaxRepairAttempts > 0 {
		return spec.MaxRepairAttempts
	}
	if engine == EngineClaudeCLI || engine == EngineCodexCLI || spec.GateValidator != nil {
		return 2
	}
	return 0
}

// executeWithWarmGateRepair runs the initial adapter execution and, if deterministic post-step
// harvesting or GateValidator reports fixable defects, performs up to maxRepairs lightweight
// --resume self-repair rounds (capped at 3 turns each) inside the same live sandbox (§3.4).
func (r *DefaultRuntime) executeWithWarmGateRepair(
	ctx context.Context,
	adapter Adapter,
	baseInv AdapterInvocation,
	maxRepairs int,
	onEvent func(ExecEvent),
) (AdapterOutput, map[string]HarvestedFile, int, error) {
	sbx := baseInv.Sandbox
	spec := baseInv.Spec

	aggOut, execErr := adapter.Execute(ctx, baseInv, onEvent)
	if tamperErr := sbx.VerifySealedScripts(); tamperErr != nil {
		return AdapterOutput{}, nil, 0, tamperErr
	}
	if execErr != nil {
		return AdapterOutput{}, nil, 0, execErr
	}

	repairAttempts := 0
	for {
		outputs, harvestErr := sbx.HarvestOutputs(spec.ExpectedOutputs, spec.MaxOutputBytes)
		var defects []string
		if harvestErr != nil {
			defects = []string{harvestErr.Error()}
		} else if spec.GateValidator != nil {
			gateDefects, fatalErr := spec.GateValidator(ctx, sbx, outputs)
			if fatalErr != nil {
				return AdapterOutput{}, nil, repairAttempts, fatalErr
			}
			defects = gateDefects
		}

		if len(defects) == 0 {
			return aggOut, outputs, repairAttempts, nil
		}

		if repairAttempts >= maxRepairs || strings.TrimSpace(aggOut.SessionID) == "" {
			if harvestErr != nil {
				return AdapterOutput{}, nil, repairAttempts, harvestErr
			}
			return AdapterOutput{}, nil, repairAttempts, fmt.Errorf("%w: %s", ErrGateValidationFailed, strings.Join(defects, "; "))
		}

		repairAttempts++
		repairPrompt := buildWarmGateRepairPrompt(spec.Language, repairAttempts, maxRepairs, defects)
		if onEvent != nil {
			onEvent(ExecEvent{
				Kind:       EventGateRepair,
				Timestamp:  time.Now().UTC(),
				SessionID:  aggOut.SessionID,
				Model:      aggOut.ResolvedModel,
				TurnNumber: repairAttempts,
				Text:       strings.Join(defects, "; "),
			})
		}

		repairInv := baseInv
		repairInv.Spec.ResumeSessionID = aggOut.SessionID
		repairInv.Spec.MaxTurns = 3
		repairInv.Spec.UserPrompt = repairPrompt

		repairOut, repairErr := adapter.Execute(ctx, repairInv, onEvent)
		if tamperErr := sbx.VerifySealedScripts(); tamperErr != nil {
			return AdapterOutput{}, nil, repairAttempts, tamperErr
		}
		if repairErr != nil {
			return AdapterOutput{}, nil, repairAttempts, repairErr
		}

		if repairOut.SessionID != "" {
			aggOut.SessionID = repairOut.SessionID
		}
		if repairOut.ResolvedModel != "" {
			aggOut.ResolvedModel = repairOut.ResolvedModel
		}
		aggOut.NumTurns += max(1, repairOut.NumTurns)
		aggOut.InputTokens += repairOut.InputTokens
		aggOut.CachedTokens += repairOut.CachedTokens
		aggOut.OutputTokens += repairOut.OutputTokens
		if repairOut.FinalText != "" {
			aggOut.FinalText = repairOut.FinalText
		}
		if len(repairOut.GeneratedPNG) > 0 {
			aggOut.GeneratedPNG = repairOut.GeneratedPNG
		}
	}
}

func buildWarmGateRepairPrompt(lang string, attempt, maxAttempts int, defects []string) string {
	var b strings.Builder
	if strings.EqualFold(lang, "en") {
		fmt.Fprintf(&b, "Deterministic post-step gate check did not pass (warm repair %d/%d). Fix ONLY the exact defects listed below in place within <= 3 turns and ensure required files under `out/` are saved:\n", attempt, maxAttempts)
	} else {
		fmt.Fprintf(&b, "出沙箱确定性门禁未通过（第 %d/%d 次热修补）。请在 3 轮以内直接原地修复以下精确缺陷，并确保契约要求的 `out/` 交付文件已保存：\n", attempt, maxAttempts)
	}
	for _, d := range defects {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			b.WriteString("- ")
			b.WriteString(trimmed)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (r *DefaultRuntime) selectRoute(ctx context.Context, spec TaskSpec) (RoleRoute, error) {
	var route RoleRoute
	if r.resolveRoute != nil {
		var err error
		route, err = r.resolveRoute(ctx, spec.ProjectID, spec.Role, spec.ComplexityTier)
		if err != nil {
			return RoleRoute{}, err
		}
	} else {
		route = defaultFallbackRoute(spec.Role, spec.ComplexityTier)
	}
	if spec.EngineOverride != "" {
		route.Engine = spec.EngineOverride
	}
	if spec.ProfileOverride != "" {
		route.ProfileID = spec.ProfileOverride
	}
	if spec.ModelOverride != "" {
		route.ModelOverride = spec.ModelOverride
	}
	if route.AppType == "" {
		if route.Engine == EngineCodexCLI {
			route.AppType = ccswitch.AppCodex
		} else {
			route.AppType = ccswitch.AppClaude
		}
	}
	return route, nil
}

func defaultFallbackRoute(role Role, tier string) RoleRoute {
	switch role {
	case RoleBlindReview:
		return RoleRoute{Engine: EngineCodexCLI, AppType: ccswitch.AppCodex, MaxTurns: 6, AllowWebSearch: true}
	case RoleConversation:
		return RoleRoute{Engine: EngineClaudeCLI, AppType: ccswitch.AppClaude, MaxTurns: 6, AllowWebSearch: true}
	case RoleSelectionEdit:
		return RoleRoute{Engine: EngineDirectHTTP, AppType: ccswitch.AppClaude, MaxTurns: 1, AllowWebSearch: false}
	case RoleMultimodal:
		return RoleRoute{Engine: EngineDirectHTTP, AppType: ccswitch.AppCodex, MaxTurns: 1, AllowWebSearch: false}
	default:
		turns := 12
		if tier == ComplexityDeep {
			turns = 20
		}
		return RoleRoute{Engine: EngineClaudeCLI, AppType: ccswitch.AppClaude, MaxTurns: turns, AllowWebSearch: true}
	}
}

func defaultWallTimeoutForRole(role Role, tier string) time.Duration {
	switch role {
	case RoleSelectionEdit:
		return 60 * time.Second
	case RoleMultimodal:
		return 4 * time.Minute
	case RoleBlindReview:
		return 15 * time.Minute
	case RoleConversation:
		return 10 * time.Minute
	default:
		if tier == ComplexityDeep {
			return 25 * time.Minute
		}
		return 15 * time.Minute
	}
}

// EvaluateAdversarialPolicy enforces §4.3 cross-model review isolation:
// when RoleBlindReview resolves to the same normalized model identifier as forbidModelID,
// it blocks with ErrSameModelReviewWarning unless waive == true (recording "same_model_waived").
func EvaluateAdversarialPolicy(role Role, resolvedModel, forbidModelID string, waive bool) (string, error) {
	if role != RoleBlindReview {
		return AdversarialNotApplicable, nil
	}
	normResolved := normalizeModelIdentifier(resolvedModel)
	normForbid := normalizeModelIdentifier(forbidModelID)
	if normForbid == "" || normResolved == "" {
		return AdversarialHeterogeneousVerified, nil
	}
	if normResolved == normForbid {
		if !waive {
			return "", ErrSameModelReviewWarning
		}
		return AdversarialSameModelWaived, nil
	}
	return AdversarialHeterogeneousVerified, nil
}

func normalizeModelIdentifier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return s
}
