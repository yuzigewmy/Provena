package executor

import (
	"context"
	"errors"
	"time"
)

type Role string

const (
	RoleWorkflowExecute Role = "workflow_execute" // 工作流主执行：大纲、求解、代码、成文
	RoleBlindReview     Role = "blind_review"     // 独立盲审 / 多轮自动审稿评审员（异构对抗）
	RoleRevision        Role = "revision"         // 审稿后定向修订 / finding_recheck
	RoleConversation    Role = "conversation"     // 右侧 Copilot 对话（只读检索 + 提案）
	RoleSelectionEdit   Role = "selection_edit"   // 局部选区快速改写（单轮无工具）
	RoleMultimodal      Role = "multimodal"       // 视觉复查与异步生图（走 direct-http）

	// SlotDeepExecute is the optional Beast Mode heavy-duty secondary routing slot for workflow_execute.
	SlotDeepExecute Role = "deep_execute"
)

func AllPrimaryRoles() []Role {
	return []Role{
		RoleWorkflowExecute,
		RoleBlindReview,
		RoleRevision,
		RoleConversation,
		RoleSelectionEdit,
		RoleMultimodal,
	}
}

func ValidRoleOrSlot(r Role) bool {
	switch r {
	case RoleWorkflowExecute, RoleBlindReview, RoleRevision, RoleConversation, RoleSelectionEdit, RoleMultimodal, SlotDeepExecute:
		return true
	default:
		return false
	}
}

type EngineKind string

const (
	EngineClaudeCLI  EngineKind = "claude-cli"
	EngineCodexCLI   EngineKind = "codex-cli"
	EngineDirectHTTP EngineKind = "direct-http"
	EngineMock       EngineKind = "mock"
)

func ValidEngineKind(k EngineKind) bool {
	switch k {
	case EngineClaudeCLI, EngineCodexCLI, EngineDirectHTTP, EngineMock:
		return true
	default:
		return false
	}
}

type SandboxPolicy string

const (
	SandboxReadOnly       SandboxPolicy = "read-only"
	SandboxWorkspaceWrite SandboxPolicy = "workspace-write"
	SandboxNoTools        SandboxPolicy = "no-tools"
)

const (
	ComplexityStandard = "standard"
	ComplexityDeep     = "deep_execute"

	AdversarialNotApplicable         = "n/a"
	AdversarialHeterogeneousVerified = "heterogeneous_verified"
	AdversarialSameModelWaived       = "same_model_waived"
)

var (
	ErrSameModelReviewWarning = errors.New("评审模型与被审稿件生成模型同源，存在自我博弈盲区；请切换异构评审档案或显式确认临时放行")
	ErrIdleTimeout            = errors.New("CLI 执行器连续静默超时，进程树已安全终止")
	ErrSealedScriptTampered   = errors.New("检测到沙箱内只读封印校验脚本被篡改，门禁已拒绝收割产物")
	ErrMissingDeliverable     = errors.New("执行器未产出契约要求的交付文件")
	ErrGateValidationFailed   = errors.New("交付产物未通过确定性门禁校验")
	ErrAdapterUnavailable     = errors.New("请求的执行引擎适配器未注册或不可用")
)

// GateValidator runs deterministic post-sandbox checks on harvested outputs before sandbox teardown.
// Returning non-empty defects (with nil error) triggers warm --resume self-repair when enabled.
type GateValidator func(ctx context.Context, sbx *Sandbox, outputs map[string]HarvestedFile) (defects []string, fatalErr error)

type ImageInput struct {
	Format string `json:"format"` // "png" | "jpeg"
	Data   []byte `json:"-"`
}

type ImageGenSpec struct {
	Prompt  string `json:"prompt"`
	Size    string `json:"size,omitempty"`
	Quality string `json:"quality,omitempty"`
}

type RevisionTicket struct {
	TicketID         string `json:"ticketId"`
	ReviewRunID      string `json:"reviewRunId,omitempty"`
	Category         string `json:"category"` // "prose_only" | "rerun_experiment" | "update_contract_ledger"
	LineRange        string `json:"lineRange,omitempty"`
	Summary          string `json:"summary"`
	EvidenceRequired bool   `json:"evidenceRequired"`
	RecheckStatus    string `json:"recheckStatus,omitempty"`
}

type VersionedFile struct {
	Path      string `json:"path"` // Relative to work/workspace/
	VersionID string `json:"versionId,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Content   []byte `json:"-"`
}

type MaterialMount struct {
	Name       string `json:"name"`       // Relative path inside work/materials/
	ObjectPath string `json:"objectPath"` // Host read-only source file path to hard-link
	SHA256     string `json:"sha256,omitempty"`
}

type OutputContract struct {
	RelPath  string `json:"relPath"` // Relative to work/ (e.g. "out/deliverable.md")
	Required bool   `json:"required"`
	MaxBytes int    `json:"maxBytes,omitempty"`
}

type TaskSpec struct {
	RunID             string           `json:"runId"`
	ProjectID         string           `json:"projectId"`
	TaskID            string           `json:"taskId,omitempty"`
	Language          string           `json:"language"` // "zh-CN" | "en"
	Role              Role             `json:"role"`
	ComplexityTier    string           `json:"complexityTier,omitempty"` // "standard" | "deep_execute"
	EngineOverride    EngineKind       `json:"engineOverride,omitempty"`
	ProfileOverride   string           `json:"profileOverride,omitempty"`
	ModelOverride     string           `json:"modelOverride,omitempty"`
	ForbidModelID     string           `json:"forbidModelId,omitempty"`
	WaiveAdversarial  bool             `json:"waiveAdversarial,omitempty"`
	AllowWebSearch    bool             `json:"allowWebSearch"`
	EnablePeerMCP     bool             `json:"enablePeerMcp,omitempty"`
	CoreRulesMarkdown string           `json:"-"` // Optional AGENTS.md content (<= 4 KB)
	Skills            []string         `json:"skills,omitempty"`
	SystemContract      string           `json:"-"`
	UserPrompt          string           `json:"-"`
	BlackboardJSON      []byte           `json:"-"`
	VerifiedSourcesJSON []byte           `json:"-"`
	EvidenceMetricsJSON []byte           `json:"-"`
	RevisionTickets     []RevisionTicket `json:"revisionTickets,omitempty"`
	WorkspaceFiles    []VersionedFile  `json:"-"`
	ReadOnlyMaterials []MaterialMount  `json:"-"`
	ExpectedOutputs   []OutputContract `json:"expectedOutputs,omitempty"`
	Sandbox           SandboxPolicy               `json:"sandbox"`
	MaxTurns          int                         `json:"maxTurns,omitempty"`
	MaxOutputBytes    int                         `json:"maxOutputBytes,omitempty"`
	MaxOutputTokens   int                         `json:"maxOutputTokens,omitempty"`
	ReasoningEffort   string                      `json:"reasoningEffort,omitempty"`
	Image             *ImageInput                 `json:"image,omitempty"`
	ImageGen          *ImageGenSpec               `json:"imageGen,omitempty"`
	WallTimeout       time.Duration               `json:"-"`
	IdleTimeout       time.Duration               `json:"-"`
	KeepSandbox       bool                        `json:"-"` // Retain sandbox across warm --resume repair attempts
	ExistingSandbox   *Sandbox                    `json:"-"`
	ResumeSessionID   string                      `json:"resumeSessionId,omitempty"`
	GateValidator     GateValidator               `json:"-"`
	MaxRepairAttempts int                         `json:"maxRepairAttempts,omitempty"`
	DisableWarmRepair bool                        `json:"disableWarmRepair,omitempty"`
	BeforeDispatch    func(context.Context) error `json:"-"`
}

type EventKind string

const (
	EventSessionInit EventKind = "session_init"
	EventThinking    EventKind = "thinking"
	EventToolCall    EventKind = "tool_call"
	EventToolResult  EventKind = "tool_result"
	EventTextDelta   EventKind = "text_delta"
	EventUsageDone   EventKind = "usage_done"
	EventPeerCritic  EventKind = "peer_critic"
	EventGateRepair  EventKind = "gate_repair"
)

type ExecEvent struct {
	Kind         EventKind `json:"kind"`
	Timestamp    time.Time `json:"timestamp"`
	SessionID    string    `json:"sessionId,omitempty"`
	Model        string    `json:"model,omitempty"`
	Text         string    `json:"text,omitempty"`
	ToolName     string    `json:"toolName,omitempty"`
	ToolInput    string    `json:"toolInput,omitempty"`
	ToolOutput   string    `json:"toolOutput,omitempty"`
	ExitCode     *int      `json:"exitCode,omitempty"`
	TurnNumber   int       `json:"turnNumber,omitempty"`
	InputTokens  int       `json:"inputTokens,omitempty"`
	CachedTokens int       `json:"cachedTokens,omitempty"`
	OutputTokens int       `json:"outputTokens,omitempty"`
	DurationMs   int64     `json:"durationMs,omitempty"`
	IsError      bool      `json:"isError,omitempty"`
}

type HarvestedFile struct {
	RelPath string `json:"relPath"`
	SHA256  string `json:"sha256"`
	Size    int    `json:"size"`
	Content []byte `json:"-"`
}

type ExecResult struct {
	RunID             string                   `json:"runId"`
	Engine            EngineKind               `json:"engine"`
	ProfileID         string                   `json:"profileId"`
	ResolvedModel     string                   `json:"resolvedModel"`
	AdversarialStatus string                   `json:"adversarialStatus"`
	PeerMCPCalls      int                      `json:"peerMcpCalls"`
	SessionID         string                   `json:"sessionId,omitempty"`
	NumTurns          int                      `json:"numTurns"`
	RepairAttempts    int                      `json:"repairAttempts"`
	InputTokens       int                      `json:"inputTokens"`
	CachedTokens      int                      `json:"cachedTokens"`
	OutputTokens      int                      `json:"outputTokens"`
	DurationMs        int64                    `json:"durationMs"`
	FinalText         string                   `json:"finalText,omitempty"`
	GeneratedPNG      []byte                   `json:"-"`
	Outputs           map[string]HarvestedFile `json:"outputs,omitempty"`
	Sandbox           *Sandbox                 `json:"-"` // Populated only when KeepSandbox=true
}

type EngineStatus struct {
	ComponentID string `json:"componentId"` // "node" | "claude-cli" | "codex-cli" | "cc-switch"
	Status      string `json:"status"`      // "ready" | "fallback" | "missing" | "tampered"
	Source      string `json:"source"`      // "bundled" | "host-fallback" | "env-override" | "none"
	Version     string `json:"version,omitempty"`
	Executable  string `json:"executable,omitempty"`
	EntryScript string `json:"entryScript,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Message     string `json:"message"`
}

type Runtime interface {
	Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error)
	ProbeEngines(ctx context.Context) ([]EngineStatus, error)
}

// Adapter executes a single CLI or direct-HTTP invocation inside an already-materialized Sandbox.
type Adapter interface {
	Kind() EngineKind
	Execute(ctx context.Context, inv AdapterInvocation, onEvent func(ExecEvent)) (AdapterOutput, error)
}

type AdapterInvocation struct {
	Spec           TaskSpec
	Sandbox        *Sandbox
	Locator        *Locator
	SubprocessEnv  []string
	ConfigDir      string
	MCPConfigPath  string
	ProxyBaseURL   string
	EphemeralToken string
	AppType        string
	WireAPI        string
	ResolvedModel  string
	ProfileID      string
}

type AdapterOutput struct {
	SessionID     string
	ResolvedModel string
	NumTurns      int
	InputTokens   int
	CachedTokens  int
	OutputTokens  int
	FinalText     string
	GeneratedPNG  []byte
}
