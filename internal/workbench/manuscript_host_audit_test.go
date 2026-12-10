package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"research-agent/internal/executor"
)

func TestManuscriptHostAuditRunsInstalledScript(t *testing.T) {
	t.Setenv("RESEARCH_SCRIPT_PYTHON", scriptRunTestPython(t))
	store, bridge, _, _ := newTestV12Workbench(t)
	project, _, err := store.createProject(t.Context(), createProjectInput{
		RequestID: "host-audit", TemplateID: "paper", Title: "Host audit",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), workflowStageKey{}, "manuscript")
	spec := executor.TaskSpec{ProjectID: project.ProjectID, WorkspaceFiles: []executor.VersionedFile{{Path: claimLedgerPath, Content: "ledger fixture"}}}
	result := executor.ExecResult{Deliverable: "Host audit manuscript"}
	// Run the actual installed script using the flags and files used in production.
	bridge.RepoAgentsDir = filepath.Join("..", "..", ".agents")
	if _, _, issues, err := bridge.checkManuscriptAttempt(ctx, spec, &result); err != nil || len(issues) != 0 {
		t.Fatalf("original script: issues=%v err=%v", issues, err)
	}

	// A diagnostic from the host script must reach the same warm-repair gate.
	bridge.RepoAgentsDir = t.TempDir()
	script := filepath.Join(bridge.RepoAgentsDir, "skills", "manuscript-audit", "scripts", "check_manuscript.py")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	const fixture = `import json, pathlib, sys
assert pathlib.Path(sys.argv[1]).read_text() == "Host audit manuscript"
assert sys.argv[sys.argv.index("--stage") + 1] == "draft"
assert pathlib.Path(sys.argv[sys.argv.index("--ledger") + 1]).read_text() == "ledger fixture"
assert pathlib.Path(sys.argv[sys.argv.index("--refs") + 1]).is_file()
assert "notation_table" in json.loads(pathlib.Path(sys.argv[sys.argv.index("--blackboard") + 1]).read_text())
print(json.dumps({"diagnostics": [{"severity": "error", "line": 3, "rule": "host-rejection", "message": "host rejected"}]}))
sys.exit(1)
`
	if err := os.WriteFile(script, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, issues, err := bridge.checkManuscriptAttempt(ctx, spec, &result)
	if err != nil || len(issues) != 1 || !strings.Contains(issues[0], "L3 [host-rejection]") {
		t.Fatalf("host rejection: issues=%v err=%v", issues, err)
	}
}

func TestManuscriptRequiresAvailableHostAudit(t *testing.T) {
	store, bridge, _, _ := newTestV12Workbench(t)
	bridge.RepoAgentsDir = t.TempDir()
	project, _, err := store.createProject(t.Context(), createProjectInput{RequestID: "missing-script", TemplateID: "paper", Title: "Audit"})
	if err != nil {
		t.Fatal(err)
	}
	spec := executor.TaskSpec{ProjectID: project.ProjectID}
	result := executor.ExecResult{Deliverable: "Draft"}
	for _, stage := range []string{"outline", "manuscript"} {
		ctx := context.WithValue(t.Context(), workflowStageKey{}, stage)
		_, _, _, err := bridge.checkManuscriptAttempt(ctx, spec, &result)
		if (err != nil) != (stage == "manuscript") {
			t.Fatalf("stage %s: %v", stage, err)
		}
	}
}
