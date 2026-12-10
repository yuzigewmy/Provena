package workbench

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
	"research-agent/internal/literature"
)

func copyAgentsTree(t *testing.T, srcRoot, dstRoot string) {
	t.Helper()
	err := filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o600)
	})
	if err != nil {
		t.Fatalf("copy .agents tree: %v", err)
	}
}

func TestStepHarvesterQuorumCitationsBlackboardHostAuditWarmRepairAndLessonPromotion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()

	repoAgents, err := filepath.Abs(filepath.Join("..", "..", ".agents"))
	if err != nil {
		t.Fatal(err)
	}
	isolatedAgents := filepath.Join(root, ".agents")
	copyAgentsTree(t, repoAgents, isolatedAgents)

	// Set up 3-library scholarly mocks (Crossref + OpenAlex + Semantic Scholar):
	// - 10.1103/kuramoto.2025: present in Crossref + OpenAlex (2/3 quorum, real Kuramoto abstract)
	// - 10.1056/oncology.2024: present in Crossref + OpenAlex (2/3 quorum, real lung cancer abstract -> triggers citation_claim_mismatch!)
	// - 10.9999/fake.2099: 0/3 hallucinated DOI
	crossrefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.EscapedPath(), "10.1103%2Fkuramoto.2025"):
			_, _ = io.WriteString(w, `{"status":"ok","message-type":"work","message":{
				"DOI":"10.1103/kuramoto.2025",
				"title":["Higher-Order Synchronization of Kuramoto Oscillators on Simplicial Complexes"],
				"container-title":["Physical Review Letters"],
				"published":{"date-parts":[[2025,4]]},
				"author":[{"given":"Elena","family":"Barreto"}]
			}}`)
		case strings.Contains(r.URL.EscapedPath(), "10.1056%2Foncology.2024"):
			_, _ = io.WriteString(w, `{"status":"ok","message-type":"work","message":{
				"DOI":"10.1056/oncology.2024",
				"title":["Adjuvant Immunotherapy in Early-Stage Lung Carcinoma Patients"],
				"container-title":["NEJM"],
				"published":{"date-parts":[[2024,8]]},
				"author":[{"given":"Marcus","family":"Lin"}]
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer crossrefSrv.Close()

	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := strings.ToLower(r.URL.EscapedPath())
		switch {
		case strings.Contains(escaped, "10.1103%2fkuramoto.2025"):
			_, _ = io.WriteString(w, `{
				"doi":"https://doi.org/10.1103/kuramoto.2025",
				"title":"Higher-Order Synchronization of Kuramoto Oscillators on Simplicial Complexes",
				"publication_year":2025,
				"authorships":[{"author":{"display_name":"Elena Barreto"}}],
				"abstract_inverted_index":{
					"Explosive":[0],"phase":[1],"transitions":[2],"and":[3],"critical":[4],"coupling":[5],
					"thresholds":[6],"govern":[7],"Kuramoto":[8],"oscillator":[9],"synchronization":[10],
					"on":[11],"higher-order":[12],"simplicial":[13],"network":[14],"topologies.":[15]
				}
			}`)
		case strings.Contains(escaped, "10.1056%2foncology.2024"):
			_, _ = io.WriteString(w, `{
				"doi":"https://doi.org/10.1056/oncology.2024",
				"title":"Adjuvant Immunotherapy in Early-Stage Lung Carcinoma Patients",
				"publication_year":2024,
				"authorships":[{"author":{"display_name":"Marcus Lin"}}],
				"abstract_inverted_index":{
					"Clinical":[0],"trial":[1],"evaluating":[2],"postoperative":[3],"immunotherapy":[4],
					"survival":[5],"in":[6],"resected":[7],"lung":[8],"carcinoma":[9],"patients.":[10]
				}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer openAlexSrv.Close()

	s2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer s2Srv.Close()

	quorum := literature.NewQuorumVerifier(literature.QuorumConfig{
		CrossrefBaseURL:        crossrefSrv.URL,
		OpenAlexBaseURL:        openAlexSrv.URL,
		SemanticScholarBaseURL: s2Srv.URL,
	})

	store, err := Open(filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fakeHome := filepath.Join(root, "fake-home")
	store.ConfigureRuntimePaths(filepath.Join(root, "no-runtime"), isolatedAgents)
	store.SetCCSwitchHostOverrides(fakeHome, filepath.Join(fakeHome, ".cc-switch", "cc-switch.db"))

	isCurr := true
	mgr, err := store.CCSwitch()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:        "mock-claude",
		AppType:   ccswitch.AppClaude,
		Name:      "Mock Claude",
		BaseURL:   "https://mock.example.com",
		APIKey:    "mock-secret-key",
		Model:     "claude-sonnet-4-5",
		IsCurrent: &isCurr,
	}); err != nil {
		t.Fatal(err)
	}

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "s1-harvest-proj",
		Title:      "高阶 Kuramoto 网络同步与三库验真项目",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed initial project blackboard locking graph notation G=(V,E) and canonical Modularity z-score = 18.7.
	if _, err := store.SaveProjectBlackboard(ctx, project.ProjectID, ManuscriptBlackboard{
		NotationTable: []BlackboardNotation{
			{Symbol: "G=(V,E)", Meaning: "simplicial base graph", FirstSection: "Introduction"},
		},
		CanonicalMetrics: []BlackboardMetric{
			{ID: "mod_z", Label: "Modularity z-score", Value: "18.7"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	tinyPNG, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	var attemptCounter atomic.Int32
	var sawRepairDefects string

	rt, err := store.ExecutorRuntime()
	if err != nil {
		t.Fatal(err)
	}

	rt.RegisterAdapter(executor.NewMockAdapter(func(_ context.Context, inv executor.AdapterInvocation, _ func(executor.ExecEvent)) (executor.AdapterOutput, error) {
		attempt := attemptCounter.Add(1)
		if attempt == 1 {
			// Attempt 1 intentionally triggers:
			// (a) Hallucinated DOI (10.9999/fake.2099) + real oncology DOI paired with false Kuramoto claim;
			// (b) Cross-section symbol drift G=(\mathcal{N},\mathcal{L}) against locked G=(V,E);
			// (c) Unproved epistemic verb "Experiments prove";
			// (d) Unpaired PNG figure without editable .svg/.py/.tex source!
			badManuscript := strings.Join([]string{
				"# Higher-Order Kuramoto Phase Transitions",
				"## Abstract",
				"We study synchronization on graphs.",
				"## Introduction",
				"Let the base interaction graph be $G=(V,E)$.",
				"## Methods",
				"In our derivation we redefine $G=(\\mathcal{N},\\mathcal{L})$ for simplicial coupling [@oncology2024; @hallucinated2099].",
				"## Results",
				"Experiments prove that Modularity z-score reaches 18.7 across Figure 1.",
				"Figure 1: Phase synchronization curve.",
				"## Conclusion",
				"Synchronization threshold scales sharply.",
				"## Limitations",
				"Finite network size bounds apply.",
				"## AI Use Disclosure",
				"Assisted drafting verified deterministically.",
			}, "\n") + "\n"
			if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "deliverable.md"), []byte(badManuscript), 0o600); err != nil {
				return executor.AdapterOutput{}, err
			}
			badDisc := `[
				{"doi":"10.9999/fake.2099","citeKey":"hallucinated2099","claimContext":"Kuramoto simplicial coupling"},
				{"doi":"10.1056/oncology.2024","citeKey":"oncology2024","claimContext":"Simplicial coupling governs Kuramoto phase synchronization on scale-free graphs."}
			]`
			if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "discovered-citations.json"), []byte(badDisc), 0o600); err != nil {
				return executor.AdapterOutput{}, err
			}
			if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "artifacts", "fig1_phase.png"), tinyPNG, 0o600); err != nil {
				return executor.AdapterOutput{}, err
			}
			return executor.AdapterOutput{
				SessionID:     "ses_s1_repair_01",
				ResolvedModel: "claude-sonnet-4-5",
				NumTurns:      3,
			}, nil
		}

		// Attempt 2 (--resume warm self-repair): verify all defects arrived in the repair prompt, then fix everything!
		sawRepairDefects = inv.Spec.UserPrompt

		fixedManuscript := strings.Join([]string{
			"# Higher-Order Kuramoto Phase Transitions",
			"## Abstract",
			"We study synchronization on graphs.",
			"## Introduction",
			"Let the base interaction graph be $G=(V,E)$.",
			"## Methods",
			"On $G=(V,E)$, critical coupling $K_c$ governs explosive Kuramoto oscillator synchronization on simplicial network topologies [@barreto2025].",
			"## Results",
			"Experiments demonstrate that Modularity z-score reaches 18.7 across Figure 1.",
			"Figure 1: Phase synchronization curve.",
			"## Conclusion",
			"Synchronization threshold scales sharply.",
			"## Limitations",
			"Finite network size bounds apply.",
			"## AI Use Disclosure",
			"Assisted drafting verified deterministically.",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "deliverable.md"), []byte(fixedManuscript), 0o600); err != nil {
			return executor.AdapterOutput{}, err
		}
		goodDisc := `[{"doi":"10.1103/kuramoto.2025","citeKey":"barreto2025","title":"Higher-Order Synchronization of Kuramoto Oscillators on Simplicial Complexes"}]`
		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "discovered-citations.json"), []byte(goodDisc), 0o600); err != nil {
			return executor.AdapterOutput{}, err
		}
		bbPatch := `{"notation_table":[{"symbol":"K_c","meaning":"critical synchronization coupling","first_section":"Methods"}]}`
		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "blackboard-patch.json"), []byte(bbPatch), 0o600); err != nil {
			return executor.AdapterOutput{}, err
		}
		svgSource := `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80"><path stroke="#0072B2" d="M10 70 L110 10"/></svg>`
		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "artifacts", "fig1_phase.svg"), []byte(svgSource), 0o600); err != nil {
			return executor.AdapterOutput{}, err
		}
		return executor.AdapterOutput{
			SessionID:     inv.Spec.ResumeSessionID,
			ResolvedModel: "claude-sonnet-4-5",
			NumTurns:      2,
		}, nil
	}))

	// Bind workflow_execute to EngineMock for deterministic execution.
	if _, err := store.SaveExecutorRouting(ctx, project.ProjectID, []UpsertRoutingSlotInput{
		{
			Role:              executor.RoleWorkflowExecute,
			Engine:            executor.EngineMock,
			AppType:           ccswitch.AppClaude,
			CCSwitchProfileID: "mock-claude",
			MaxTurns:          12,
		},
	}); err != nil {
		t.Fatal(err)
	}

	harvestRes, err := store.ExecuteAndHarvestStep(ctx, StepHarvestRequest{
		TargetWorkspacePath: "paper/manuscript.md",
		CheckStage:          "final",
		QuorumVerifier:      quorum,
		Spec: executor.TaskSpec{
			RunID:     "run_s1_full_01",
			ProjectID: project.ProjectID,
			TaskID:    "task_paper_draft",
			Language:  "en",
			Role:      executor.RoleWorkflowExecute,
			Sandbox:   executor.SandboxWorkspaceWrite,
			Skills:    SkillsForWorkflowTask("paper", "figure_and_draft", false),
		},
	})
	if err != nil {
		t.Fatalf("ExecuteAndHarvestStep failed: %v", err)
	}

	// Verify all 4 categories of defects were caught on Attempt 1 and sent to --resume warm repair!
	for _, expectedNeedle := range []string{
		"10.9999/fake.2099",
		"citation_claim_mismatch",
		"blackboard_symbol_drift",
		"unproved_epistemic_verb",
		"fig1_phase.png",
	} {
		if !strings.Contains(sawRepairDefects, expectedNeedle) {
			t.Fatalf("expected warm repair prompt to report %q, got:\n%s", expectedNeedle, sawRepairDefects)
		}
	}

	if harvestRes.ExecResult.RepairAttempts != 1 || len(harvestRes.VerifiedNewDOIs) != 1 || harvestRes.VerifiedNewDOIs[0] != "10.1103/kuramoto.2025" {
		t.Fatalf("unexpected harvest result: repairs=%d newDOIs=%v", harvestRes.ExecResult.RepairAttempts, harvestRes.VerifiedNewDOIs)
	}
	if !harvestRes.BlackboardSaved || !harvestRes.LessonRecorded || len(harvestRes.SavedArtifacts) != 2 {
		t.Fatalf("expected blackboardSaved, lessonRecorded, and 2 paired figure artifacts, got %+v", harvestRes)
	}

	// Verify alias [@barreto2025] was rewritten to canonical [@ref-<hex>] matching literature_citations!
	wantCanonKey := citationKey("10.1103/kuramoto.2025")
	if !strings.Contains(harvestRes.DeliverableDoc.Content, "[@"+wantCanonKey+"]") {
		t.Fatalf("expected canonical citation key [@%s] in harvested manuscript:\n%s", wantCanonKey, harvestRes.DeliverableDoc.Content)
	}
	genModel, err := store.WorkspaceVersionGeneratorModel(ctx, project.ProjectID, harvestRes.DeliverableDoc.VersionID)
	if err != nil || genModel != "claude-sonnet-4-5" {
		t.Fatalf("expected generator_model=claude-sonnet-4-5, got %q (%v)", genModel, err)
	}

	// Verify merged blackboard contains K_c.
	updatedBB, _, err := store.LoadProjectBlackboard(ctx, project.ProjectID)
	if err != nil || len(updatedBB.NotationTable) != 2 {
		t.Fatalf("expected 2 blackboard notation entries after patch merge, got %+v (%v)", updatedBB, err)
	}

	// Verify research/lessons-learned.md was auto-populated, and test human-confirmed promotion via HTTP API!
	lessonsWF, err := store.workspaceFile(ctx, project.ProjectID, ProjectLessonsWorkspacePath)
	if err != nil {
		t.Fatalf("expected %s in workspace: %v", ProjectLessonsWorkspacePath, err)
	}
	lessonsDoc, err := store.readWorkspaceDocument(lessonsWF)
	if err != nil {
		t.Fatal(err)
	}
	lessonIDMatch := regexp.MustCompile(`\[(lesson-[0-9a-f]+)\]`).FindStringSubmatch(lessonsDoc.Content)
	if lessonIDMatch == nil {
		t.Fatalf("expected [lesson-...] header in lessons-learned.md, got:\n%s", lessonsDoc.Content)
	}

	handler := NewHandler(store, nil, HandlerConfig{})
	promoteBody, _ := json.Marshal(PromoteLessonInput{
		LessonID:    lessonIDMatch[1],
		TargetSkill: "section-drafting",
		RuleSummary: "跨节引用图定义时严格复用黑板锁定的 G=(V,E)，且实证指标禁用 prove 动词。",
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/projects/"+project.ProjectID+"/lessons/promote", bytes.NewReader(promoteBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /lessons/promote = %d: %s", rec.Code, rec.Body.String())
	}
	promotedSkillBytes, err := os.ReadFile(filepath.Join(isolatedAgents, "skills", "section-drafting", "SKILL.md"))
	if err != nil || !strings.Contains(string(promotedSkillBytes), lessonIDMatch[1]) {
		t.Fatalf("expected promoted lesson %s in isolated section-drafting/SKILL.md", lessonIDMatch[1])
	}

	// Finally, verify tampering with 0444 check_manuscript.py inside the sandbox is caught red-handed and aborts harvesting!
	rt.RegisterAdapter(executor.NewMockAdapter(func(_ context.Context, inv executor.AdapterInvocation, _ func(executor.ExecEvent)) (executor.AdapterOutput, error) {
		sbxScript := filepath.Join(inv.Sandbox.WorkDir, ".agents", "skills", "manuscript-audit", "scripts", "check_manuscript.py")
		_ = os.Chmod(sbxScript, 0o600)
		_ = os.WriteFile(sbxScript, []byte("import sys; sys.exit(0)\n"), 0o600)
		_ = os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "deliverable.md"), []byte("# Tampered\n"), 0o600)
		return executor.AdapterOutput{SessionID: "ses_tamper", NumTurns: 1}, nil
	}))
	_, tamperErr := store.ExecuteAndHarvestStep(ctx, StepHarvestRequest{
		TargetWorkspacePath: "paper/tampered.md",
		QuorumVerifier:      quorum,
		Spec: executor.TaskSpec{
			RunID:     "run_s1_tamper_02",
			ProjectID: project.ProjectID,
			Role:      executor.RoleWorkflowExecute,
			Sandbox:   executor.SandboxWorkspaceWrite,
			Skills:    []string{"manuscript-audit"},
		},
	})
	if !errors.Is(tamperErr, executor.ErrSealedScriptTampered) {
		t.Fatalf("expected ErrSealedScriptTampered on sandbox script tamper, got %v", tamperErr)
	}
	if _, statErr := store.workspaceFile(ctx, project.ProjectID, "paper/tampered.md"); statErr == nil {
		t.Fatal("tampered run MUST NOT commit deliverable to workspace_versions")
	}
}
