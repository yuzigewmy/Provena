package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultMaxWarmRepairs   = 2
	DefaultWarmRepairTurns  = 3
)

// RepairExhaustedError preserves the gate diagnostic after the final warm retry.
type RepairExhaustedError struct {
	Attempts int
	Err      error
}

func (e *RepairExhaustedError) Error() string { return e.Err.Error() }
func (e *RepairExhaustedError) Unwrap() error { return e.Err }

// DispatchConfig carries resolved provider routing and transient home projection
// into Coordinator without creating a package import cycle with internal/ccswitch.
type DispatchConfig struct {
	Engine            EngineKind
	ProfileID         string
	Model             string
	AppType           string // "claude" | "codex"
	AuthMode          string // "api_key" | "oauth"
	BaseURL           string
	APIKey            string
	ExtraHeaders      map[string]string
	ReasoningEffort   string
	WireAPI           string
	MaxTurns          int
	AllowWebSearch    bool
	EnablePeerMCP     bool
	AdversarialStatus string
	MaxProxyRequests  int
	OnDispatch        func(context.Context) error
	ProjectHome       func(runDir, proxyBaseURL, proxySecret, peerMCPURL string, allowWebSearch bool) (env map[string]string, cleanup func() error, err error)
}

// DispatchResolver resolves a TaskSpec into a concrete DispatchConfig.
type DispatchResolver func(ctx context.Context, spec TaskSpec) (DispatchConfig, error)

// GateCheckFunc validates a harvested ExecResult. Returning a non-empty repairPrompt
// triggers warm --resume self-repair inside the preserved sandbox (up to MaxWarmRepairs).
type GateCheckFunc func(ctx context.Context, staged *StagedSandbox, result *ExecResult) (repairPrompt string, err error)

// Coordinator orchestrates sandbox staging, zero-secret loopback credential proxy,
// in-step peer-critic MCP bridge, dual CLI / direct-http execution, sealed script
// integrity verification, and warm --resume self-repair.
type Coordinator struct {
	RunsRoot         string
	RepoAgentsDir    string
	Proxy            *CredentialProxy
	PeerMCP          *PeerCriticMCPBridge
	Resolve          DispatchResolver
	ClaudeBinary     func() (cmd string, argsPrefix []string, ready bool)
	CodexBinary      func() (cmd string, argsPrefix []string, ready bool)
	RuntimePaths     []string
	MaxWarmRepairs   int
}

// Run executes spec once (no custom gate hook) and cleans up its transient sandbox
// unless spec.KeepWorkDir is true.
func (c *Coordinator) Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error) {
	return c.RunWithGate(ctx, spec, onEvent, nil)
}

// RunWithGate executes spec with optional deterministic post-sandbox gating and
// up to MaxWarmRepairs (default 2) lightweight `--resume` self-repair rounds (§3.4).
func (c *Coordinator) RunWithGate(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent), gate GateCheckFunc) (ExecResult, error) {
	if c.Resolve == nil {
		return ExecResult{}, errors.New("executor coordinator missing DispatchResolver")
	}
	cfg, err := c.Resolve(ctx, spec)
	if err != nil {
		return ExecResult{}, err
	}
	if spec.MaxTurns <= 0 && cfg.MaxTurns > 0 {
		spec.MaxTurns = cfg.MaxTurns
	}

	// Direct-HTTP fast bypass (no sandbox, no CLI subprocess).
	if cfg.Engine == EngineDirectHTTP {
		adapter, err := NewDirectHTTPAdapter(cfg.BaseURL, cfg.Model, cfg.APIKey, cfg.ReasoningEffort)
		if err != nil {
			return ExecResult{}, err
		}
		res, err := adapter.Run(ctx, spec, onEvent)
		if err != nil {
			return res, err
		}
		res.ProfileID = cfg.ProfileID
		res.AdversarialStatus = cfg.AdversarialStatus
		if gate != nil {
			if _, gateErr := gate(ctx, nil, &res); gateErr != nil {
				return res, gateErr
			}
		}
		return res, nil
	}

	// 1. Stage or reuse transient sandbox.
	var staged *StagedSandbox
	if spec.ReuseWorkDir != "" {
		staged = &StagedSandbox{
			RunDir:        filepathDirSafe(spec.ReuseWorkDir),
			WorkDir:       spec.ReuseWorkDir,
			SealedScripts: map[string]string{},
			HostScripts:   map[string]string{},
			InitialFiles:  map[string]string{},
		}
	} else {
		staged, err = StageSandbox(c.RunsRoot, c.RepoAgentsDir, spec)
		if err != nil {
			return ExecResult{}, err
		}
	}
	if !spec.KeepWorkDir {
		defer func() { _ = staged.Cleanup() }()
	}

	// 2. Register zero-secret loopback credential proxy lease (for API key profiles).
	var proxyBaseURL, proxySecret string
	if c.Proxy != nil && cfg.AuthMode != "oauth" && strings.TrimSpace(cfg.BaseURL) != "" {
		providerKind := "openai"
		if cfg.AppType == "claude" || cfg.Engine == EngineClaudeCLI {
			providerKind = "anthropic"
		}
		lease, err := c.Proxy.RegisterRun(ProxyTarget{
			RunID:           spec.RunID,
			ProviderKind:    providerKind,
			UpstreamBaseURL: cfg.BaseURL,
			APIKey:          cfg.APIKey,
			ExtraHeaders:    cfg.ExtraHeaders,
			MaxRequests:     cfg.MaxProxyRequests,
			OnDispatch:      cfg.OnDispatch,
		})
		if err != nil {
			return ExecResult{}, fmt.Errorf("register loopback credential proxy: %w", err)
		}
		defer lease.Revoke()
		proxyBaseURL = lease.BaseURL
		proxySecret = lease.AuthSecret
	}

	// 3. Register optional in-step heterogeneous peer-critic MCP bridge (§3.7).
	var peerMCPURL string
	var peerLease PeerMCPLease
	if c.PeerMCP != nil && spec.EnablePeerMCP && cfg.EnablePeerMCP && spec.Role != RoleBlindReview {
		lease, err := c.PeerMCP.RegisterRun(spec.RunID, spec.ProjectID, staged.WorkDir, DefaultMaxPeerMCPCalls, c.peerConsultHandler(spec, cfg.Model), onEvent)
		if err == nil {
			peerLease = lease
			peerMCPURL = lease.Endpoint
			defer lease.Revoke()
		}
	}

	// 4. Project isolated .claude-home or .codex-home under staged.RunDir.
	var projEnv map[string]string
	if cfg.ProjectHome != nil {
		envMap, cleanupHome, err := cfg.ProjectHome(staged.RunDir, proxyBaseURL, proxySecret, peerMCPURL, spec.AllowWebSearch && cfg.AllowWebSearch)
		if err != nil {
			return ExecResult{}, fmt.Errorf("project transient config home: %w", err)
		}
		projEnv = envMap
		if !spec.KeepWorkDir && cleanupHome != nil {
			defer func() { _ = cleanupHome() }()
		}
	}

	// 5. Execute CLI engine (and perform up to MaxWarmRepairs --resume rounds on gate failure).
	maxRepairs := c.MaxWarmRepairs
	if maxRepairs <= 0 {
		maxRepairs = DefaultMaxWarmRepairs
	}
	currentSpec := spec
	currentSpec.AllowWebSearch = spec.AllowWebSearch && cfg.AllowWebSearch

	var finalRes ExecResult
	for attempt := 0; attempt <= maxRepairs; attempt++ {
		res, runErr := c.invokeCLI(ctx, cfg.Engine, currentSpec, staged.WorkDir, projEnv, onEvent)
		res.RunDir = staged.RunDir
		res.ProfileID = cfg.ProfileID
		if res.Engine == "" {
			res.Engine = cfg.Engine
		}
		if res.ResolvedModel == "" {
			res.ResolvedModel = cfg.Model
		}
		res.ComplexityTier = spec.ComplexityTier
		if res.ComplexityTier == "" {
			res.ComplexityTier = ComplexityStandard
		}
		res.AdversarialStatus = cfg.AdversarialStatus
		res.RepairAttempts = attempt
		if peerLease.Calls != nil {
			res.PeerMCPCalls = peerLease.Calls()
		}
		if runErr != nil {
			return res, runErr
		}

		// Harvest outputs and verify 0444 sealed script hashes.
		if harvestErr := HarvestSandbox(staged, currentSpec, &res); harvestErr != nil {
			if errors.Is(harvestErr, ErrScriptTampered) {
				return res, harvestErr
			}
			return res, harvestErr
		}

		if gate == nil {
			return res, nil
		}
		repairPrompt, gateErr := gate(ctx, staged, &res)
		if gateErr == nil {
			return res, nil
		}
		finalRes = res
		if attempt >= maxRepairs {
			return finalRes, &RepairExhaustedError{Attempts: attempt, Err: gateErr}
		}
		if strings.TrimSpace(repairPrompt) == "" || res.SessionID == "" {
			return finalRes, gateErr
		}

		// Emit gate_repair event and warm-resume the exact same sandbox & session.
		if onEvent != nil {
			onEvent(ExecEvent{
				Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
				Kind:      EventGateRepair,
				Engine:    cfg.Engine,
				SessionID: res.SessionID,
				Summary:   fmt.Sprintf("门禁未通过，发起第 %d/%d 次 --resume 热修补：%s", attempt+1, maxRepairs, truncateTelemetry(repairPrompt, 240)),
			})
		}
		currentSpec.ResumeSessionID = res.SessionID
		// The manuscript stays available for editing, but rejected sidecars
		// must be proposed again before the next attempt can accept them.
		if err := clearRejectedSidecars(staged.WorkDir); err != nil {
			return finalRes, err
		}
		currentSpec.UserPrompt = repairPrompt + "\n本次需保留的新文献和黑板变更请重新输出到 out/discovered-citations.json 与 out/blackboard-patch.json。"
		currentSpec.MaxTurns = DefaultWarmRepairTurns
	}
	return finalRes, errors.New("warm self-repair attempts exhausted")
}

func clearRejectedSidecars(workDir string) error {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range []string{"out/discovered-citations.json", "out/blackboard-patch.json"} {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("prepare warm repair: %w", err)
		}
	}
	return nil
}

func (c *Coordinator) invokeCLI(ctx context.Context, engine EngineKind, spec TaskSpec, workDir string, projEnv map[string]string, onEvent func(ExecEvent)) (ExecResult, error) {
	switch engine {
	case EngineClaudeCLI:
		if c.ClaudeBinary == nil {
			return ExecResult{}, errors.New("claude-cli binary locator not configured")
		}
		cmd, prefix, ready := c.ClaudeBinary()
		if !ready {
			return ExecResult{}, errors.New("claude-cli 运行时未就绪，请检查 runtime/claude-cli 或环境变量")
		}
		prepends := append([]string{PrependDirOf(cmd)}, c.RuntimePaths...)
		env := SanitizedEnv(osEnviron(), projEnv, prepends...)
		adapter := &ClaudeAdapter{Command: cmd, ArgsPrefix: prefix}
		return adapter.Run(ctx, spec, workDir, env, onEvent)

	case EngineCodexCLI:
		if c.CodexBinary == nil {
			return ExecResult{}, errors.New("codex-cli binary locator not configured")
		}
		cmd, prefix, ready := c.CodexBinary()
		if !ready {
			return ExecResult{}, errors.New("codex-cli 运行时未就绪，请检查 .provena/runtime/codex-cli 或重新运行 scripts/bundle-runtime.sh")
		}
		codexDir := PrependDirOf(cmd)
		codexPathDir := filepath.Join(filepath.Dir(codexDir), "codex-path")
		prepends := append([]string{codexDir, codexPathDir}, c.RuntimePaths...)
		env := SanitizedEnv(osEnviron(), projEnv, prepends...)
		adapter := &CodexAdapter{Command: cmd, ArgsPrefix: prefix}
		return adapter.Run(ctx, spec, workDir, env, onEvent)

	default:
		return ExecResult{}, fmt.Errorf("unsupported CLI engine %q", engine)
	}
}

func (c *Coordinator) peerConsultHandler(parentSpec TaskSpec, parentModel string) PeerConsultFunc {
	return func(ctx context.Context, req PeerConsultRequest) (PeerConsultResponse, error) {
		prompt := "你是独立的异构盲审专家，正在为正在执行中的科研步骤提供简明、犀利、可落地的第二意见（只读核查，不要改写文件）。\n" +
			"重点寻找：逻辑漏洞、统计/零模型缺失、假设过强或引文证据断层。\n\n" +
			"咨询问题：" + req.Question
		if req.TargetContent != "" {
			prompt += "\n\n参考文件（" + req.TargetRelPath + "）：\n" + req.TargetContent
		}
		peerSpec := TaskSpec{
			RunID:            parentSpec.RunID + "_peer",
			ProjectID:        parentSpec.ProjectID,
			Language:         parentSpec.Language,
			Role:             RoleBlindReview,
			ForbidModelID:    parentModel,
			WaiveAdversarial: true, // Mid-step advisory allows fallback if only one model is configured
			AllowWebSearch:   false,
			EnablePeerMCP:    false, // Never recurse peer MCP
			UserPrompt:       prompt,
			Sandbox:          SandboxReadOnly,
			MaxTurns:         2,
			WallTimeout:      90 * time.Second,
			ResumeSessionID:  req.ResumeSessionID,
		}
		res, err := c.Run(ctx, peerSpec, nil)
		if err != nil {
			return PeerConsultResponse{}, err
		}
		return PeerConsultResponse{
			Critique:  strings.TrimSpace(res.Deliverable),
			Model:     res.ResolvedModel,
			SessionID: res.SessionID,
		}, nil
	}
}

func filepathDirSafe(p string) string {
	p = strings.TrimRight(p, "/\\")
	if idx := strings.LastIndexAny(p, "/\\"); idx > 0 {
		return p[:idx]
	}
	return p
}

var osEnviron = defaultOSEnviron
