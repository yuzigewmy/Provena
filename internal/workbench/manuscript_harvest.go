package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

type taskSidecarsKey struct{}

// Accepted runs can contribute references to later checks within a single task.
type taskHarvest struct {
	items   []acceptedSidecars
	sources []reviewSource
}

func checkTaskCitations(ctx context.Context, markdown string, frozen []reviewSource, required bool) error {
	if pending, ok := ctx.Value(taskSidecarsKey{}).(*taskHarvest); ok {
		frozen = append(frozen, pending.sources...)
	}
	return checkWorkflowCitations(markdown, frozen, required)
}

type gateSourcesKey struct{}
type workflowStageKey struct{}

// A coordinator run can produce several rejected attempts. Only the accepted
// attempt is attached to the task, which may itself still fail or be cancelled.
type acceptedSidecars struct {
	works    []literature.Work
	patch    []byte
	markdown string
}

func (a acceptedSidecars) empty() bool {
	return len(a.works) == 0 && len(a.patch) == 0
}

func (b *ExecutorBridge) checkManuscriptAttempt(ctx context.Context, spec executor.TaskSpec, result *executor.ExecResult) (acceptedSidecars, []reviewSource, []string, error) {
	var candidate acceptedSidecars
	if spec.ProjectID == "" {
		return candidate, nil, nil, nil
	}
	stage, _ := ctx.Value(workflowStageKey{}).(string)
	var sources []reviewSource
	var issues []string
	if stage != "" || len(result.DiscoveredCitations) != 0 {
		existing, err := b.Store.listCitations(ctx, spec.ProjectID, 0, -1)
		if err != nil {
			return candidate, nil, nil, err
		}
		if pending, ok := ctx.Value(taskSidecarsKey{}).(*taskHarvest); ok {
			for _, earlier := range pending.items {
				for _, work := range earlier.works {
					existing = append(existing, Citation{Work: work})
				}
			}
		}
		attempt, defects := verifyManuscriptCitations(ctx, b.Quorum, result.Deliverable, existing, result.DiscoveredCitations)
		candidate.works = attempt.Works
		result.Deliverable, sources, issues = attempt.Markdown, attempt.Sources, defects
	}
	if result.Deliverable == "" {
		return candidate, sources, issues, nil
	}

	bb, _, _, err := b.Store.loadProjectBlackboard(ctx, spec.ProjectID)
	if err != nil {
		return candidate, nil, nil, err
	}
	if len(result.BlackboardPatchJSON) != 0 {
		merged, err := mergeBlackboardPatch(bb, result.BlackboardPatchJSON)
		if err != nil {
			issues = append(issues, err.Error())
		} else {
			bb = merged
			candidate.patch = result.BlackboardPatchJSON
			candidate.markdown = result.Deliverable
		}
	}
	issues = append(issues, manuscriptDrift(result.Deliverable, bb)...)
	if stage == "manuscript" {
		diagnostics, err := b.auditManuscript(ctx, spec, result.Deliverable, sources, bb)
		if err != nil {
			return candidate, nil, nil, err
		}
		for _, d := range diagnostics {
			if d.Severity == "error" {
				issues = append(issues, fmt.Sprintf("L%d [%s] %s", d.Line, d.Rule, d.Message))
			}
		}
	}
	return candidate, sources, issues, nil
}

func manuscriptDrift(markdown string, bb ManuscriptBlackboard) []string {
	var issues []string
	for _, d := range checkBlackboardDrift(markdown, bb, "draft") {
		if d.Severity == "error" || d.Rule == "blackboard_notation_drift" || d.Rule == "blackboard_metric_drift" {
			issues = append(issues, d.Message)
		}
	}
	return issues
}

func (s *Store) commitSidecars(ctx context.Context, tx *sql.Tx, projectID string, candidate acceptedSidecars) error {
	for _, work := range candidate.works {
		if _, _, err := saveCitationWith(ctx, tx, projectID, work); err != nil {
			return err
		}
	}
	if len(candidate.patch) == 0 {
		return nil
	}
	// A user can edit the blackboard while the CLI is running. Merge against
	// the current version under the task-completion transaction's write lock.
	current, _, sha, err := s.loadBlackboardWith(ctx, tx, projectID)
	if err != nil {
		return err
	}
	merged, err := mergeBlackboardPatch(current, candidate.patch)
	if err != nil {
		return fmt.Errorf("%w: %v", errWorkspaceConflict, err)
	}
	if drift := manuscriptDrift(candidate.markdown, merged); len(drift) != 0 {
		return fmt.Errorf("%w: %s", errWorkspaceConflict, drift[0])
	}
	raw, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	content := string(raw) + "\n"
	file := workspaceTextFile(manuscriptBlackboardPath, content)
	if file.SHA256 == sha {
		return nil
	}
	if _, err := s.insertWorkspaceVersion(ctx, tx, projectID, file, &content); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE projects SET blackboard_sha256 = ? WHERE project_id = ?`, file.SHA256, projectID)
	return err
}
