package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
	"research-agent/internal/literature"
	"research-agent/internal/runtimepkg"
)

const (
	gatePaperTitle = "Sediment transport in tidal channels"
	gateAbstract   = "Tidal currents transport sediment through branching estuarine channels."
	previousDOI    = "10.1000/previous"
	finalDOI       = "10.1000/final"
)

// Re-execute the test binary as the CLI so Windows and Unix exercise real sandbox
// harvesting and --resume, without a shell, model, or external literature service.
func TestWorkflowCitationCLI(t *testing.T) {
	sep := slices.Index(os.Args, "--citation-scenario")
	if sep < 0 {
		return
	}
	scenario := os.Args[sep+1]
	doi, symbol := finalDOI, "T"
	claim := "Tidal currents transport sediment through estuarine channels"
	suffix := ""
	switch scenario {
	case "mismatch":
		claim = "Glacial bacteria metabolize carbohydrates in freezing temperatures"
	case "late-rejection":
		suffix = " Additional result [@ref-invalid; missing-at]."
	case "repair", "repair-without-sidecars":
		if !slices.Contains(os.Args, "--resume") {
			doi, symbol = "10.1000/rejected", "X"
			suffix = " Additional result [@ref-invalid; missing-at]."
		}
	}
	body := fmt.Sprintf("%s [@%s].%s", claim, citationKey(doi), suffix)
	if scenario == "repair-without-sidecars" && slices.Contains(os.Args, "--resume") {
		if err := os.WriteFile(filepath.Join("out", "deliverable.md"), []byte("Repaired without additional sources."), 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Println(`{"type":"result","session_id":"fixture-session","result":"done","num_turns":1}`)
		return
	}
	citations, err := json.Marshal([]executor.DiscoveredCitation{{DOI: doi, Title: gatePaperTitle, ClaimContext: gateAbstract}})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"deliverable.md":            body,
		"discovered-citations.json": string(citations),
		"blackboard-patch.json":     fmt.Sprintf(`{"notation_table":[{"symbol":%q,"meaning":"tidal flux"}]}`, symbol),
	} {
		if err := os.WriteFile(filepath.Join("out", name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println(`{"type":"result","session_id":"fixture-session","result":"done","num_turns":1}`)
}

func TestWorkflowCitationGatesCommitOnlyAcceptedAttempt(t *testing.T) {
	for _, scenario := range []string{"accepted", "single-source", "mismatch", "late-rejection", "repair", "repair-without-sidecars", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			store, bridge, _, _ := newTestV12Workbench(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				doi := "10.1000/" + path.Base(r.URL.Path)
				switch {
				case strings.HasPrefix(r.URL.Path, "/cr/works/"):
					fmt.Fprintf(w, `{"status":"ok","message-type":"work","message":{"DOI":%q,"title":[%q],"abstract":%q,"author":[{"given":"Jane","family":"Doe"}]}}`, doi, gatePaperTitle, gateAbstract)
				case strings.HasPrefix(r.URL.Path, "/oa/works/") && scenario != "single-source":
					fmt.Fprintf(w, `{"doi":%q,"title":%q,"authorships":[{"author":{"display_name":"Jane Doe"}}]}`, "https://doi.org/"+doi, gatePaperTitle)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			bridge.Quorum = literature.NewQuorumVerifierWithEndpoints(server.URL+"/cr", server.URL+"/oa", server.URL+"/s2", server.URL+"/arxiv")
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(runtimepkg.EnvClaudeBin, bin)
			bridge.Coordinator.ClaudeBinary = func() (string, []string, bool) {
				return bin, []string{"-test.run=^TestWorkflowCitationCLI$", "--", "--citation-scenario", scenario}, true
			}
			_, err = bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
				ID: "fixture", Name: "Fixture", AppType: ccswitch.AppClaude, BaseURL: server.URL, APIKey: "test-only", Model: "fixture",
			})
			if err != nil {
				t.Fatal(err)
			}
			project, _, err := store.createProject(ctx, createProjectInput{RequestID: "start-project", Title: "Estuary", TemplateID: "paper"})
			if err != nil {
				t.Fatal(err)
			}
			id := project.ProjectID
			_, _, err = store.saveCitation(ctx, id, literature.Work{DOI: previousDOI, Title: "Previously accepted paper", Abstract: "Earlier reference."})
			if err != nil {
				t.Fatal(err)
			}
			initialBoard, err := store.saveProjectBlackboard(ctx, id, ManuscriptBlackboard{NotationTable: []NotationEntry{{Symbol: "N", Meaning: "sample size"}}})
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = store.applyWorkflow(ctx, id, workflowStart, workflowRequest{RequestID: "run", ThroughStep: "outline"}, true)
			if err != nil {
				t.Fatal(err)
			}
			task, err := store.claimQueuedTask(ctx, id, true)
			if err != nil {
				t.Fatal(err)
			}
			result, gateErr := store.generateTaskResult(ctx, nil, id, task)
			passed := scenario == "accepted" || scenario == "repair" || scenario == "repair-without-sidecars" || scenario == "cancel"
			if (gateErr == nil) != passed {
				t.Fatalf("unexpected gate result: %v", gateErr)
			}
			if scenario == "late-rejection" && !strings.Contains(gateErr.Error(), "本轮来源清单之外") {
				t.Fatalf("expected rejection by the caller's workflow citation gate, got %v", gateErr)
			}
			assertOriginal := func() {
				t.Helper()
				refs, err := store.listCitations(ctx, id, 0, 10)
				if err != nil || len(refs) != 1 || refs[0].DOI != previousDOI {
					t.Fatalf("previous library changed: %+v, %v", refs, err)
				}
				file, err := store.workspaceFile(ctx, id, manuscriptBlackboardPath)
				if err != nil || file.VersionID != initialBoard.VersionID {
					t.Fatalf("previous blackboard version changed: %+v, %v", file, err)
				}
			}
			assertOriginal()
			status, message := planOutcome(ctx.Err(), gateErr, task.TaskID)
			if scenario == "cancel" {
				run, err := store.latestWorkflow(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				_, _, err = store.applyWorkflow(ctx, id, workflowCancel, workflowRequest{RequestID: "cancel", RunID: run.RunID, ExpectedRevision: run.Revision}, true)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := store.finishTask(ctx, id, task, status, message, result); err != nil {
				t.Fatal(err)
			}
			var markdown string
			if err := store.db.QueryRowContext(ctx, "SELECT markdown FROM tasks WHERE task_id = ?", task.TaskID).Scan(&markdown); err != nil {
				t.Fatal(err)
			}
			if !passed || scenario == "cancel" {
				assertOriginal()
				if markdown != "" {
					t.Fatalf("unaccepted markdown was saved: %q", markdown)
				}
				return
			}
			if scenario == "repair-without-sidecars" {
				assertOriginal()
				if markdown != "Repaired without additional sources." {
					t.Fatalf("unexpected final manuscript: %q", markdown)
				}
				return
			}
			if !strings.Contains(markdown, citationKey(finalDOI)) || strings.Contains(markdown, "missing-at") {
				t.Fatalf("wrong accepted manuscript: %q", markdown)
			}
			refs, err := store.listCitations(ctx, id, 0, 10)
			if err != nil || len(refs) != 2 || refs[0].DOI != finalDOI || refs[1].DOI != previousDOI {
				t.Fatalf("unexpected accepted citations: %+v, %v", refs, err)
			}
			board, _, _, err := store.loadProjectBlackboard(ctx, id)
			if err != nil || len(board.NotationTable) != 2 || board.NotationTable[0].Symbol != "N" || board.NotationTable[1].Symbol != "T" {
				t.Fatalf("unexpected accepted blackboard: %+v, %v", board, err)
			}
		})
	}
}
