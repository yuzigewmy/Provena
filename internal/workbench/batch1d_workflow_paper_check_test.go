package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestEvidenceTokenMatchesMetricBoundsHugeExponents(t *testing.T) {
	target := big.NewRat(125, 1)
	start := time.Now()
	for _, bad := range []string{
		"1e999999999",
		"-1e-999999999",
		"1." + strings.Repeat("0", 300) + "5",
		strings.Repeat("9", 200),
	} {
		if evidenceTokenMatchesMetric(bad, target) {
			t.Fatalf("expected huge/malformed token %q to return false", bad)
		}
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("bounded check took %v, expected near-instantaneous", elapsed)
	}
	if !evidenceTokenMatchesMetric("1.25e2", target) {
		t.Fatal("expected valid scientific notation 1.25e2 to match 125")
	}
	if !evidenceTokenMatchesMetric("12.5%", big.NewRat(1, 8)) {
		t.Fatal("expected 12.5% to match 0.125")
	}
}

func TestProposalCustomStepOrderDepsAndAssembly(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. Putting check before defense must be rejected for both proposal-v1 and proposal-v2.
	if _, err := validateWorkflowStepOrder(proposalWorkflowV1, []string{"sources", "outline", "manuscript", "check", "defense"}); !errors.Is(err, errWorkflowStepOrder) {
		t.Fatalf("proposal-v1 check before defense = %v, want errWorkflowStepOrder", err)
	}
	badOrderV2 := []string{"sources", "outline", "background", "literature", "objectives", "methods", "feasibility", "schedule", "manuscript", "check", "defense"}
	if _, err := validateWorkflowStepOrder(proposalWorkflow, badOrderV2); !errors.Is(err, errWorkflowStepOrder) {
		t.Fatalf("proposal-v2 check before defense = %v, want errWorkflowStepOrder", err)
	}

	// 2. Placing defense BEFORE the 6 sections must still assemble all 6 sections (including schedule) and exclude defense.
	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "prop-order-p1",
		Title:      "开题顺序回归",
		TemplateID: "proposal",
	})
	if err != nil {
		t.Fatal(err)
	}
	customOrder := []string{"sources", "outline", "defense", "background", "literature", "objectives", "methods", "feasibility", "schedule", "manuscript", "check"}
	if _, err := validateWorkflowStepOrder(proposalWorkflow, customOrder); err != nil {
		t.Fatalf("expected valid custom order with defense before sections, got %v", err)
	}
	optsJSON, err := json.Marshal(map[string]any{"stepOrder": customOrder})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "prop-custom-run-1"
	now := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO workflow_runs (run_id, project_id, status, step_no, checkpoints, created_at, workflow_key, evidence_json, options_json, project_title)
		VALUES (?, ?, 'RUNNING', 9, 0, ?, ?, '[]', ?, ?)
	`, runID, project.ProjectID, now, proposalWorkflow, string(optsJSON), project.Title); err != nil {
		t.Fatal(err)
	}
	// Populate SUCCEEDED artifacts for defense (step 2) and the 6 sections (steps 3..8).
	stepBodies := map[int]string{
		2: "## 开题答辩提纲\n\nDEFENSE_SENTINEL_MUST_NOT_APPEAR_IN_MANUSCRIPT\n",
		3: "## 选题背景与意义\n\n背景内容。\n",
		4: "## 研究现状\n\n现状内容。\n",
		5: "## 目标与研究内容\n\n目标内容。\n",
		6: "## 研究方法与技术路线\n\n方法内容。\n",
		7: "## 可行性与创新\n\n可行性内容。\n",
		8: "## 进度与预期成果\n\nSCHEDULE_SENTINEL_MUST_APPEAR\n",
	}
	for step, md := range stepBodies {
		if _, err := store.db.ExecContext(ctx, `
			INSERT INTO tasks (project_id, task_id, instruction, status, markdown, created_at, workflow_run_id, workflow_step, workflow_superseded, inputs_json)
			VALUES (?, ?, 'step', 'SUCCEEDED', ?, ?, ?, ?, 0, '[]')
		`, project.ProjectID, fmt.Sprintf("t-step-%d", step), md, now, runID, step); err != nil {
			t.Fatal(err)
		}
	}

	res, err := store.assembleProposal(ctx, project, Task{workflowRunID: runID, workflowStep: 9}, nil)
	if err != nil {
		t.Fatalf("assembleProposal failed: %v", err)
	}
	if strings.Contains(res.markdown, "DEFENSE_SENTINEL_MUST_NOT_APPEAR_IN_MANUSCRIPT") {
		t.Fatalf("manuscript erroneously embedded defense artifact:\n%s", res.markdown)
	}
	if !strings.Contains(res.markdown, "SCHEDULE_SENTINEL_MUST_APPEAR") {
		t.Fatalf("manuscript dropped schedule section:\n%s", res.markdown)
	}
}

func TestExperimentV2ChecklistDepAndLeadingSkip(t *testing.T) {
	// 1. experiment-v2 must reject checklist before scope (empty context).
	if _, err := validateWorkflowStepOrder(experimentWorkflow, []string{"checklist", "scope", "plan"}); !errors.Is(err, errWorkflowStepOrder) {
		t.Fatalf("experiment-v2 checklist before scope = %v, want errWorkflowStepOrder", err)
	}
	// Placing checklist after scope (used for middle-step skip durability) remains allowed.
	if _, err := validateWorkflowStepOrder(experimentWorkflow, []string{"scope", "checklist", "plan"}); err != nil {
		t.Fatalf("experiment-v2 scope->checklist->plan should pass, got %v", err)
	}
	if _, err := validateWorkflowStepOrder(experimentWorkflow, []string{"scope", "plan", "checklist"}); err != nil {
		t.Fatalf("experiment-v2 canonical order should pass, got %v", err)
	}
}
