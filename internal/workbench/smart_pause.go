package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	hitlCoPilot    = "co-pilot"     // Default: 3 hard human checkpoints
	hitlGateAuto   = "gate-auto"    // Overnight autonomous mode with 4 SmartPause circuit breakers
	hitlStepByStep = "step-by-step" // Pause after every single completed step
)

func parseHITLMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case hitlCoPilot:
		return hitlCoPilot, true
	case hitlGateAuto:
		return hitlGateAuto, true
	case hitlStepByStep:
		return hitlStepByStep, true
	default:
		return "", false
	}
}

func workflowPauseSettings(projectMode string, templateCheckpoints bool, turnMode string) (checkpoints, confirmEach bool) {
	switch normalizeHITLModeOrDefault(projectMode) {
	case hitlStepByStep:
		return true, true
	case hitlGateAuto:
		return false, false
	default:
		return workflowCheckpoints(templateCheckpoints, turnMode), turnMode == turnModeConfirmAll
	}
}

// workflowSmartPause uses the same snapshot as the step transition.
func (s *Store) workflowSmartPause(ctx context.Context, tx *sql.Tx, projectID, mode string, budgetReached bool) (SmartPauseDecision, error) {
	signal := SmartPauseSignal{BudgetCapReached: budgetReached}
	ledger, err := s.readProjectClaimLedger(ctx, tx, projectID)
	if err != nil {
		return SmartPauseDecision{}, err
	}
	if ledger != nil {
		signal.RefutedCoreClaims = ledger.Refuted
	}
	var roundsJSON string
	err = tx.QueryRowContext(ctx, `SELECT rounds_json FROM automatic_reviews
		WHERE project_id = ? ORDER BY rowid DESC LIMIT 1`, projectID).Scan(&roundsJSON)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SmartPauseDecision{}, err
	}
	if err == nil {
		var rounds []automaticReviewRound
		if err := json.Unmarshal([]byte(roundsJSON), &rounds); err != nil {
			return SmartPauseDecision{}, err
		}
		signal.StalledReviewRounds = countStalledReviewRounds(rounds)
	}
	return evaluateSmartPause(mode, signal), nil
}

func normalizeHITLModeOrDefault(raw string) string {
	if norm, ok := parseHITLMode(raw); ok {
		return norm
	}
	return hitlCoPilot
}

// SmartPauseSignal captures the four AutoResearchClaw v0.4 / EvoScientist / AutoSci
// triggers that safely suspend a gate-auto run and wake the human researcher (§5.6).
type SmartPauseSignal struct {
	ConsecutiveRepairFailures int
	RepairLimitReached        bool
	RefutedCoreClaims         int
	StalledReviewRounds       int
	BudgetCapReached          bool
	IsHardCheckpoint          bool
}

// SmartPauseDecision reports whether execution must pause for human intervention.
type SmartPauseDecision struct {
	ShouldPause bool   `json:"shouldPause"`
	ReasonCode  string `json:"reasonCode,omitempty"`
	Message     string `json:"message,omitempty"`
}

// evaluateSmartPause evaluates whether a project's current HITL mode requires pausing.
func evaluateSmartPause(hitlMode string, sig SmartPauseSignal) SmartPauseDecision {
	mode := normalizeHITLModeOrDefault(hitlMode)

	// Step-by-step pauses after every single step.
	if mode == hitlStepByStep {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "STEP_BY_STEP_REVIEW",
			Message:     "当前项目处于逐段精雕模式（step-by-step），已暂停等待研究者审阅当前产出。",
		}
	}

	// Universal safety triggers (apply in BOTH co-pilot and gate-auto).
	if sig.RepairLimitReached || sig.ConsecutiveRepairFailures >= 2 {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "SMART_PAUSE_REPAIR_FAILED",
			Message:     fmt.Sprintf("SmartPause 熔断：单步门禁热修已连续 %d 次失败，已暂停并保留诊断日志待人工介入。", sig.ConsecutiveRepairFailures),
		}
	}
	if sig.RefutedCoreClaims > 0 {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "SMART_PAUSE_CLAIM_REFUTED",
			Message:     fmt.Sprintf("SmartPause 熔断：主张-证据账本检测到 %d 条核心主张被实验证伪（refuted），需研究者拍板是否转向研究分支。", sig.RefutedCoreClaims),
		}
	}
	if sig.StalledReviewRounds >= 2 {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "SMART_PAUSE_REVIEW_STALLED",
			Message:     fmt.Sprintf("SmartPause 熔断：自动审稿分数已连续 %d 轮停滞或倒退，已暂停防无效循环。", sig.StalledReviewRounds),
		}
	}
	if sig.BudgetCapReached {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "SMART_PAUSE_BUDGET_CAP",
			Message:     "SmartPause 熔断：已触及单项目模型调用/Token 预算阈值，已暂停待确认调高额度。",
		}
	}

	if mode == hitlCoPilot && sig.IsHardCheckpoint {
		return SmartPauseDecision{
			ShouldPause: true,
			ReasonCode:  "HARD_CHECKPOINT",
			Message:     "已到达不可外包的人类检查点（co-pilot），请拍板确认后继续。",
		}
	}

	return SmartPauseDecision{ShouldPause: false}
}

// checkProjectSmartPause inspects current project HITL mode and claim-ledger refuted status.
func (s *Store) checkProjectSmartPause(ctx context.Context, projectID string, sig SmartPauseSignal) SmartPauseDecision {
	mode := s.getProjectHITLMode(ctx, projectID)
	if sig.RefutedCoreClaims == 0 {
		if file, err := s.workspaceFile(ctx, projectID, claimLedgerPath); err == nil {
			if doc, err := s.readWorkspaceDocument(file); err == nil {
				summary := parseClaimLedgerMarkdown(doc.Content)
				sig.RefutedCoreClaims = summary.Refuted
			}
		}
	}
	return evaluateSmartPause(mode, sig)
}
