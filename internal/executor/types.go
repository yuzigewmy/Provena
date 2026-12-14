// Package executor provides the unified CLI & direct-HTTP execution contract
// between Provena's middle-layer workbench and lower-layer autonomous engines
// (Claude CLI, Codex CLI, and multimodal direct-HTTP bypass).
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Role identifies a business execution slot mapped in CC-Switch role routing.
type Role string

const (
	RoleWorkflowExecute Role = "workflow_execute" // Primary workflow execution: outline, modeling, code, drafting
	RoleDeepExecute     Role = "deep_execute"     // Optional Beast Mode escalation tier for heavy derivations/simulations
	RoleBlindReview     Role = "blind_review"     // Independent / multi-perspective / automatic blind review (adversarial)
	RoleRevision        Role = "revision"         // Post-review targeted revision / finding_recheck
	RoleConversation    Role = "conversation"     // Right-hand AI Copilot (default CLI read-only sandbox)
	RoleSelectionEdit   Role = "selection_edit"   // Local selection rewrite (single-turn fast bypass)
	RoleMultimodal      Role = "multimodal"       // Vision review, PaperBanana VLM Critic, and async image generation
)

// AllRoles returns the canonical ordered list of configurable routing slots.
func AllRoles() []Role {
	return []Role{
		RoleWorkflowExecute,
		RoleDeepExecute,
		RoleBlindReview,
		RoleRevision,
		RoleConversation,
		RoleSelectionEdit,
		RoleMultimodal,
	}
}

// ValidRole reports whether r is a recognized execution role.
func ValidRole(r Role) bool {
	switch r {
	case RoleWorkflowExecute, RoleDeepExecute, RoleBlindReview, RoleRevision,
		RoleConversation, RoleSelectionEdit, RoleMultimodal:
		return true
	default:
		return false
	}
}

// EngineKind identifies the concrete execution backend.
type EngineKind string

const (
	EngineClaudeCLI  EngineKind = "claude-cli"
	EngineCodexCLI   EngineKind = "codex-cli"
	EngineDirectHTTP EngineKind = "direct-http"
)

// ValidEngine reports whether e is a recognized engine kind.
func ValidEngine(e EngineKind) bool {
	switch e {
	case EngineClaudeCLI, EngineCodexCLI, EngineDirectHTTP:
		return true
	default:
		return false
	}
}

// SandboxPolicy constrains filesystem and tool permissions inside the transient sandbox.
type SandboxPolicy string

const (
	SandboxReadOnly       SandboxPolicy = "read-only"       // Copilot / blind review: read materials & workspace, no workspace mutation
	SandboxWorkspaceWrite SandboxPolicy = "workspace-write" // Workflow execute / revision / modeling: full sandbox write + Python
	SandboxNoTools        SandboxPolicy = "no-tools"        // Single-turn pure text / multimodal API bypass
)

// EventKind identifies normalized JSONL stream events emitted to workbench & UI SSE.
type EventKind string

const (
	EventSessionInit EventKind = "session_init"
	EventThinking    EventKind = "thinking"
	EventToolCall    EventKind = "tool_call"
	EventToolResult  EventKind = "tool_result"
	EventTextDelta   EventKind = "text_delta"
	EventPeerCritic  EventKind = "peer_critic"
	EventGateRepair  EventKind = "gate_repair"
	EventUsageDone   EventKind = "usage_done"
	EventError       EventKind = "error"
)

const (
	ComplexityStandard    = "standard"
	ComplexityDeepExecute = "deep_execute"

	AdversarialNA            = "n/a"
	AdversarialHeterogeneous = "heterogeneous_verified"
	AdversarialSameWaived    = "same_model_waived"
	AdversarialSameBlocked   = "same_model_blocked"
)

var (
	ErrIdleTimeout         = errors.New("executor idle watchdog triggered")
	ErrOutputLimitExceeded = errors.New("executor output exceeded limit")
	ErrSameModelBlocked    = errors.New("blind review model matches manuscript generator model")
	ErrScriptTampered      = errors.New("sealed evaluation script SHA-256 mismatch")
)

// GateRepairExhaustedError indicates deterministic post-sandbox gate checks failed
// across the initial run and all configured warm --resume repair attempts.
type GateRepairExhaustedError struct {
	Repairs   int
	MaxRepair int
	Cause     error
}

func (e *GateRepairExhaustedError) Error() string {
	if e == nil || e.Cause == nil {
		return "warm self-repair attempts exhausted"
	}
	return e.Cause.Error()
}

func (e *GateRepairExhaustedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// VersionedFile is a project workspace text file staged into work/workspace/.
type VersionedFile struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Content   string `json:"content"`
}

// MaterialMount describes an uploaded project material linked read-only (0444) into work/materials/.
type MaterialMount struct {
	Name       string `json:"name"`
	SourcePath string `json:"sourcePath,omitempty"` // Existing object path to hardlink (0444)
	Content    []byte `json:"-"`                    // Optional PII-masked copy materialized directly
	PIIMasked  bool   `json:"piiMasked,omitempty"`
}

// OutputContract declares an expected deliverable inside work/out/.
type OutputContract struct {
	RelPath  string `json:"relPath"`
	Required bool   `json:"required"`
}

// RevisionTicket is a FAROS-style typed revision ticket compiled from blind review findings.
type RevisionTicket struct {
	TicketID         string `json:"ticketId"`
	ReviewID         string `json:"reviewId,omitempty"`
	ReviewRunID      string `json:"reviewRunId,omitempty"`
	ReviewKind       string `json:"reviewKind,omitempty"`
	RoundNumber      int    `json:"roundNumber,omitempty"`
	SourceVersionID  string `json:"sourceVersionId,omitempty"`
	SourcePath       string `json:"sourcePath,omitempty"`
	StartByte        *int   `json:"startByte,omitempty"`
	EndByte          *int   `json:"endByte,omitempty"`
	TargetStatus     string `json:"targetStatus,omitempty"`
	FindingNumber    int    `json:"findingNumber"`
	Category         string `json:"category"` // "prose_only" | "rerun_experiment" | "update_contract_ledger"
	LineStart        int    `json:"lineStart"`
	LineEnd          int    `json:"lineEnd"`
	Quote            string `json:"quote,omitempty"`
	Finding          string `json:"finding"`
	Suggestion       string `json:"suggestion"`
	EvidenceRequired bool   `json:"evidenceRequired"`
	RecheckStatus    string `json:"recheckStatus,omitempty"` // "open" | "verified" | "blocked"
}

// TaskSpec carries all inputs, policies, and mounts for a single execution run.
type TaskSpec struct {
	RunID               string           `json:"runId"`
	ProjectID           string           `json:"projectId"`
	Language            string           `json:"language,omitempty"`       // "zh-CN" | "en" (single-language mount)
	Role                Role             `json:"role"`
	ComplexityTier      string           `json:"complexityTier,omitempty"` // "standard" | "deep_execute"
	ProfileOverride     string           `json:"profileOverride,omitempty"`
	ForbidModelID       string           `json:"forbidModelId,omitempty"`
	WaiveAdversarial    bool             `json:"waiveAdversarial,omitempty"`
	AllowWebSearch      bool             `json:"allowWebSearch"`
	EnablePeerMCP       bool             `json:"enablePeerMcp,omitempty"`
	Skills              []string         `json:"skills,omitempty"`
	SystemContract      string           `json:"systemContract,omitempty"`
	UserPrompt          string           `json:"userPrompt"`
	BlackboardJSON      []byte           `json:"blackboardJson,omitempty"`
	RevisionTickets     []RevisionTicket `json:"revisionTickets,omitempty"`
	WorkspaceFiles      []VersionedFile  `json:"workspaceFiles,omitempty"`
	ReadOnlyMaterials   []MaterialMount  `json:"readOnlyMaterials,omitempty"`
	VerifiedSourcesJSON []byte           `json:"verifiedSourcesJson,omitempty"`
	EvidenceMetricsJSON []byte           `json:"evidenceMetricsJson,omitempty"`
	ExplicitScope       bool             `json:"explicitScope,omitempty"`
	ExpectedOutputs     []OutputContract `json:"expectedOutputs,omitempty"`
	Sandbox             SandboxPolicy    `json:"sandbox"`
	MaxTurns            int              `json:"maxTurns,omitempty"`
	MaxOutputBytes      int              `json:"maxOutputBytes,omitempty"`
	WallTimeout         time.Duration    `json:"-"`
	IdleTimeout         time.Duration    `json:"-"`
	ResumeSessionID     string           `json:"resumeSessionId,omitempty"`
	ReuseWorkDir        string           `json:"-"` // Set during warm --resume self-repair to keep sandbox intact
	KeepWorkDir         bool             `json:"-"` // Caller manages sandbox cleanup (for gate + warm repair)
}

// ExecEvent is one normalized event emitted during execution.
type ExecEvent struct {
	Seq       int64           `json:"seq"`
	Timestamp string          `json:"timestamp"`
	Kind      EventKind       `json:"kind"`
	Engine    EngineKind      `json:"engine,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Model     string          `json:"model,omitempty"`
	Turn      int             `json:"turn,omitempty"`
	ToolName  string          `json:"toolName,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	Text      string          `json:"text,omitempty"`
	ExitCode  *int            `json:"exitCode,omitempty"`
	Usage     *UsageStats     `json:"usage,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
}

// UsageStats tracks token consumption and turn count for billing and auditing.
type UsageStats struct {
	InputTokens  int64 `json:"inputTokens"`
	CachedTokens int64 `json:"cachedTokens"`
	OutputTokens int64 `json:"outputTokens"`
	NumTurns     int   `json:"numTurns"`
	DurationMs   int64 `json:"durationMs"`
}

// HarvestedArtifact represents an auxiliary file emitted under work/out/artifacts/.
type HarvestedArtifact struct {
	RelPath string `json:"relPath"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Content []byte `json:"-"`
}

// DiscoveredCitation represents a new web-discovered reference written to out/discovered-citations.json.
type DiscoveredCitation struct {
	Key           string   `json:"key,omitempty"`
	DOI           string   `json:"doi,omitempty"`
	ArXivID       string   `json:"arxivId,omitempty"`
	Title         string   `json:"title,omitempty"`
	Authors       []string `json:"authors,omitempty"`
	Year          int      `json:"year,omitempty"`
	Journal       string   `json:"journal,omitempty"`
	URL           string   `json:"url,omitempty"`
	ClaimContext  string   `json:"claimContext,omitempty"`
}

// ExecResult summarizes a completed execution run and its harvested outputs.
type ExecResult struct {
	RunID               string               `json:"runId"`
	Engine              EngineKind           `json:"engine"`
	ProfileID           string               `json:"profileId,omitempty"`
	ResolvedModel       string               `json:"resolvedModel,omitempty"`
	ComplexityTier      string               `json:"complexityTier,omitempty"`
	AdversarialStatus   string               `json:"adversarialStatus"`
	SessionID           string               `json:"sessionId,omitempty"`
	Deliverable         string               `json:"deliverable,omitempty"`
	DeliverablePath     string               `json:"deliverablePath,omitempty"`
	WorkDir             string               `json:"workDir,omitempty"`
	RunDir              string               `json:"runDir,omitempty"`
	BlackboardPatchJSON []byte               `json:"blackboardPatchJson,omitempty"`
	DiscoveredCitations []DiscoveredCitation `json:"discoveredCitations,omitempty"`
	UpdatedWorkspace    []VersionedFile      `json:"updatedWorkspace,omitempty"`
	Artifacts           []HarvestedArtifact  `json:"artifacts,omitempty"`
	PeerMCPCalls        int                  `json:"peerMcpCalls"`
	RepairAttempts      int                  `json:"repairAttempts"`
	RepairExhausted     bool                 `json:"repairExhausted,omitempty"`
	Usage               UsageStats           `json:"usage"`
	Events              []ExecEvent          `json:"events,omitempty"`
}

// EngineStatus describes runtime readiness of one engine.
type EngineStatus struct {
	Engine  EngineKind `json:"engine"`
	Ready   bool       `json:"ready"`
	Source  string     `json:"source"`
	Version string     `json:"version,omitempty"`
	Message string     `json:"message"`
}

// Runtime is the sole execution contract consumed by internal/workbench.
type Runtime interface {
	Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error)
	ProbeEngines(ctx context.Context) ([]EngineStatus, error)
}
