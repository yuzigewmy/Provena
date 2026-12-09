package ccswitch

import (
	"strings"

	"research-agent/internal/executor"
)

const (
	AdversarialPolicyWarnAllowWaive = "warn_allow_waive"
	AdversarialPolicyStrictBlock    = "strict_block"
	AdversarialPolicyDisabled       = "disabled"
)

// RoleRoute maps one business role to an engine, CC-Switch profile, and safety guardrails.
type RoleRoute struct {
	Scope             string              `json:"scope"` // "global" or projectId
	Role              executor.Role       `json:"role"`
	Engine            executor.EngineKind `json:"engine"`
	ProfileID         string              `json:"profileId"`
	MaxTurns          int                 `json:"maxTurns"`
	AllowWebSearch    bool                `json:"allowWebSearch"`
	EnablePeerMCP     bool                `json:"enablePeerMcp"`
	AdversarialPolicy string              `json:"adversarialPolicy"`
	UpdatedAt         string              `json:"updatedAt,omitempty"`
}

// DefaultRoutes returns the locked v1.2 6+1 role routing defaults (§4.3, §4.5, §10).
func DefaultRoutes() []RoleRoute {
	return []RoleRoute{
		{
			Scope:             "global",
			Role:              executor.RoleWorkflowExecute,
			Engine:            executor.EngineClaudeCLI,
			ProfileID:         "anthropic-official",
			MaxTurns:          12,
			AllowWebSearch:    true,
			EnablePeerMCP:     true,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
		{
			Scope:             "global",
			Role:              executor.RoleDeepExecute,
			Engine:            executor.EngineClaudeCLI,
			ProfileID:         "", // Empty means inherit workflow_execute unless explicitly configured
			MaxTurns:          20,
			AllowWebSearch:    true,
			EnablePeerMCP:     true,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
		{
			Scope:             "global",
			Role:              executor.RoleBlindReview,
			Engine:            executor.EngineCodexCLI,
			ProfileID:         "openai-official",
			MaxTurns:          6,
			AllowWebSearch:    true,
			EnablePeerMCP:     false,
			AdversarialPolicy: AdversarialPolicyWarnAllowWaive,
		},
		{
			Scope:             "global",
			Role:              executor.RoleRevision,
			Engine:            executor.EngineClaudeCLI,
			ProfileID:         "anthropic-official",
			MaxTurns:          12,
			AllowWebSearch:    true,
			EnablePeerMCP:     false,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
		{
			Scope:             "global",
			Role:              executor.RoleConversation,
			Engine:            executor.EngineClaudeCLI, // Locked decision #3: Copilot defaults to CLI read-only sandbox
			ProfileID:         "anthropic-official",
			MaxTurns:          6,
			AllowWebSearch:    true,
			EnablePeerMCP:     false,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
		{
			Scope:             "global",
			Role:              executor.RoleSelectionEdit,
			Engine:            executor.EngineDirectHTTP,
			ProfileID:         "deepseek-v3",
			MaxTurns:          1,
			AllowWebSearch:    false,
			EnablePeerMCP:     false,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
		{
			Scope:             "global",
			Role:              executor.RoleMultimodal,
			Engine:            executor.EngineDirectHTTP,
			ProfileID:         "modelscope-openai",
			MaxTurns:          1,
			AllowWebSearch:    false,
			EnablePeerMCP:     false,
			AdversarialPolicy: AdversarialPolicyDisabled,
		},
	}
}

// DefaultSandboxForRole returns the locked sandbox policy per role (§4.3).
func DefaultSandboxForRole(role executor.Role) executor.SandboxPolicy {
	switch role {
	case executor.RoleBlindReview, executor.RoleConversation:
		return executor.SandboxReadOnly
	case executor.RoleSelectionEdit, executor.RoleMultimodal:
		return executor.SandboxNoTools
	default:
		return executor.SandboxWorkspaceWrite
	}
}

// AdversarialVerdict is the outcome of comparing manuscript generator model vs blind reviewer model.
type AdversarialVerdict struct {
	Allowed          bool   `json:"allowed"`
	SameModelWarning bool   `json:"sameModelWarning"`
	Status           string `json:"status"` // "heterogeneous_verified" | "same_model_waived" | "same_model_blocked" | "n/a"
	GeneratorModel   string `json:"generatorModel,omitempty"`
	ReviewerModel    string `json:"reviewerModel,omitempty"`
	WarningMessage   string `json:"warningMessage,omitempty"`
}

// CheckAdversarial enforces the locked v1.1/v1.2 decision:
// "醒目告警 + 允许临时放行并记 same_model_waived".
func CheckAdversarial(generatorModel, reviewerModel string, waived bool) AdversarialVerdict {
	gen := normalizeModelIdentifier(generatorModel)
	rev := normalizeModelIdentifier(reviewerModel)
	if gen == "" || rev == "" {
		return AdversarialVerdict{
			Allowed:        true,
			Status:         executor.AdversarialNA,
			GeneratorModel: strings.TrimSpace(generatorModel),
			ReviewerModel:  strings.TrimSpace(reviewerModel),
		}
	}
	if gen != rev {
		return AdversarialVerdict{
			Allowed:        true,
			Status:         executor.AdversarialHeterogeneous,
			GeneratorModel: strings.TrimSpace(generatorModel),
			ReviewerModel:  strings.TrimSpace(reviewerModel),
		}
	}
	warnMsg := "当前评审模型（" + strings.TrimSpace(reviewerModel) + "）与被审稿件的生成模型同源，存在自我博弈盲区。建议在 CC-Switch 路由中指定异构评审模型，或勾选「临时放行」继续（报告与审计表将如实标记 same_model_waived）。"
	if waived {
		return AdversarialVerdict{
			Allowed:          true,
			SameModelWarning: true,
			Status:           executor.AdversarialSameWaived,
			GeneratorModel:   strings.TrimSpace(generatorModel),
			ReviewerModel:    strings.TrimSpace(reviewerModel),
			WarningMessage:   warnMsg,
		}
	}
	return AdversarialVerdict{
		Allowed:          false,
		SameModelWarning: true,
		Status:           executor.AdversarialSameBlocked,
		GeneratorModel:   strings.TrimSpace(generatorModel),
		ReviewerModel:    strings.TrimSpace(reviewerModel),
		WarningMessage:   warnMsg,
	}
}

func normalizeModelIdentifier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	// Strip common provider prefixes like "anthropic/", "openai/" when comparing identity.
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}
