package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/literature"
)

func TestCitationOccurrences(t *testing.T) {
	md := strings.Join([]string{
		"# 复杂网络同步与渗流机制",
		"",
		"在多层网络中，高阶耦合诱发爆炸同步相变 [@ref-aaa11111; @10.1000/real-kuramoto]；与此同时，时序单纯形亦呈现渗流阈值 [cite:arxiv:2501.09999, ref-bbb22222]。",
		"English prose (e.g. Fig. 2 and Smith et al. 2025) confirms spectral bounds \\cite{ref-aaa11111, 10.1000/final-accepted}. Second sentence on",
		"wrapped line cites bare doi:10.1000/real-kuramoto and `[@ref-inline-code-ignored]`.",
		"",
		"```markdown",
		"代码围栏内的示例 [@ref-fenced-ignored] 与 doi:10.1000/fenced-ignored 不应计入正文。",
		"```",
		"",
		"## 参考文献",
		"- [1] Lovelace A. Higher-order Kuramoto synchronization [@ref-bib-ignored]. https://doi.org/10.1000/bib-ignored",
	}, "\n")

	occs := citationOccurrences(md)
	var gotKeys []string
	var gotLines []int
	for _, occ := range occs {
		gotKeys = append(gotKeys, occ.Key)
		gotLines = append(gotLines, occ.Line)
		if strings.Contains(occ.Key, "ignored") {
			t.Fatalf("unexpected ignored citation extracted from code or bibliography: %+v", occ)
		}
	}

	wantKeys := []string{
		"ref-aaa11111",
		"10.1000/real-kuramoto",
		"arxiv:2501.09999",
		"ref-bbb22222",
		"ref-aaa11111",
		"10.1000/final-accepted",
		"10.1000/real-kuramoto",
	}
	wantLines := []int{3, 3, 3, 3, 4, 4, 4}
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("expected %d occurrences %v, got %d: %+v", len(wantKeys), wantKeys, len(gotKeys), occs)
	}
	for i := range wantKeys {
		if gotKeys[i] != wantKeys[i] || gotLines[i] != wantLines[i] {
			t.Fatalf("occurrence[%d] = (%s, L%d), want (%s, L%d); full=%+v", i, gotKeys[i], gotLines[i], wantKeys[i], wantLines[i], occs[i])
		}
	}
	if !strings.Contains(occs[6].Sentence, "wrapped line cites bare") {
		t.Fatalf("expected second English sentence starting on line 4 to include wrapped line 5, got %q", occs[6].Sentence)
	}
}

func TestWorkflowCitationSentenceScreening(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub CLI script")
	}
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PROVENA_ALLOW_HOST_CLI_FALLBACK", "0")
	t.Setenv("PROVENA_CODEX_BIN", "")

	var crossrefKuramotoHits atomic.Int32
	var leakedProse atomic.Bool

	checkNoProseLeak := func(r *http.Request) {
		raw := strings.ToLower(r.URL.String())
		for _, forbidden := range []string{"alphafold", "protein", "folding", "secretprose"} {
			if strings.Contains(raw, forbidden) {
				leakedProse.Store(true)
			}
		}
	}

	crossrefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkNoProseLeak(r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "real-kuramoto"):
			crossrefKuramotoHits.Add(1)
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/real-kuramoto","title":["Higher-order Kuramoto synchronization on multilayer networks"],"container-title":["Physical Review E"],"published":{"date-parts":[[2025]]},"author":[{"given":"Ada","family":"Lovelace"}],"abstract":"We study explosive synchronization transitions in multilayer Kuramoto oscillators with simplicial higher-order coupling."}}`))
		case strings.Contains(r.URL.Path, "single-only"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/single-only","title":["Uncorroborated Single Source Paper"],"published":{"date-parts":[[2024]]},"abstract":"Single source abstract on network motifs and clustering coefficients."}}`))
		case strings.Contains(r.URL.Path, "manual-reg"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/manual-reg","title":["Manual Registered Reference"],"container-title":["Chaos"],"published":{"date-parts":[[2024]]},"author":[{"given":"Leonhard","family":"Euler"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer crossrefSrv.Close()

	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkNoProseLeak(r)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "real-kuramoto") {
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/real-kuramoto","title":"Higher-order Kuramoto synchronization on multilayer networks","publication_year":2025,"authorships":[{"author":{"display_name":"Ada Lovelace"}}],"abstract_inverted_index":{"We":[0],"study":[1],"explosive":[2],"synchronization":[3],"in":[4],"multilayer":[5],"Kuramoto":[6],"oscillators.":[7]}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer openAlexSrv.Close()

	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkNoProseLeak(r)
		http.NotFound(w, r)
	}))
	defer downSrv.Close()

	kuramotoKey := citationKey("10.1000/real-kuramoto")
	singleKey := citationKey("10.1000/single-only")

	stubDir := t.TempDir()
	fakeClaude := filepath.Join(stubDir, "claude")
	modeFile := filepath.Join(stubDir, "mode.txt")
	if err := os.WriteFile(modeFile, []byte("prose_mismatch"), 0o644); err != nil {
		t.Fatal(err)
	}

	cliScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "claude-code 1.2.3"
  exit 0
fi
MODE=$(cat %q)
mkdir -p out
if [ "$MODE" = "prose_mismatch" ]; then
  # Same candidate cited twice in one attempt: 1st sentence matches, 2nd sentence on line 7 mismatches!
  cat <<'EOF' > out/deliverable.md
# 论文大纲

## 引言
Explosive Kuramoto synchronization emerges in multilayer oscillator networks [@%s].

## 错误引文
AlphaFold secretprose predicts protein folding amino acid tertiary structure accurately [@%s].
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/real-kuramoto","title":"Higher-order Kuramoto synchronization on multilayer networks","authors":["Ada Lovelace"],"year":2025,"claimContext":"Explosive Kuramoto synchronization emerges in multilayer networks."}]
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"done","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi
if [ "$MODE" = "single_source" ]; then
  cat <<'EOF' > out/deliverable.md
# 论文大纲

## 引言
Network motifs and clustering coefficients shape dynamics [@%s].
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/single-only","title":"Uncorroborated Single Source Paper","year":2024}]
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"done","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi
exit 1
`, modeFile, kuramotoKey, kuramotoKey, singleKey)
	if err := os.WriteFile(fakeClaude, []byte(cliScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVENA_CLAUDE_BIN", fakeClaude)

	dataDir := t.TempDir()
	repoAgentsDir := filepath.Join("..", "..", ".agents")
	store, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	bridge, err := NewExecutorBridge(store, dataDir, repoAgentsDir, "http://127.0.0.1:18096")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bridge.Close() }()
	bridge.Quorum = literature.NewQuorumVerifierWithEndpoints(crossrefSrv.URL, openAlexSrv.URL, downSrv.URL, downSrv.URL)
	store.SetExecutorBridge(bridge)

	if _, err := bridge.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:       "claude-cite-test",
		AppType:  ccswitch.AppClaude,
		Name:     "Claude Cite Test",
		BaseURL:  "http://127.0.0.1:19996",
		APIKey:   "test-token-cite-112233",
		Model:    "claude-sonnet-4-6",
		AuthMode: ccswitch.AuthModeAPIKey,
	}); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{ExecutorBridge: bridge})

	callHTTP := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}

	waitStopped := func(projectID string) WorkflowRun {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			res := callHTTP(http.MethodGet, projectsPath+"/"+projectID+"/workflow", "", http.StatusOK)
			var snap struct {
				Run *WorkflowRun `json:"run"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Run != nil && snap.Run.Status != "RUNNING" && snap.Run.Status != "QUEUED" {
				return *snap.Run
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for workflow to stop, last=%+v", snap.Run)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// 1. Model claimContext matches, 1st sentence matches, 2nd sentence on line 7 mismatches -> rejected, 1 metadata lookup, 0 prose leaked.
	p1, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "cite-mm-proj",
		Title:      "正文逐句核对",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPost, projectsPath+"/"+p1.ProjectID+"/workflow", `{"requestId":"cite-mm-start","checkpoints":true}`, http.StatusCreated)
	run1 := waitStopped(p1.ProjectID)
	if run1.Steps[0].Status != taskFailed {
		t.Fatalf("expected prose sentence mismatch on line 7 to reject step, got %+v", run1.Steps[0])
	}
	if !strings.Contains(run1.Steps[0].Message, "第 7 行") || !strings.Contains(run1.Steps[0].Message, kuramotoKey) {
		t.Fatalf("expected error message to report citation key %s and line 7, got %q", kuramotoKey, run1.Steps[0].Message)
	}
	if got := crossrefKuramotoHits.Load(); got != 1 {
		t.Fatalf("expected metadata fetched once per unique candidate despite 2 citing sentences, got %d hits", got)
	}
	if leakedProse.Load() {
		t.Fatal("bibliographic HTTP request leaked manuscript prose")
	}

	// 2. Single-source hit -> rejected with key, line 4, and repair hint.
	if err := os.WriteFile(modeFile, []byte("single_source"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "cite-single-proj",
		Title:      "单源引文拒绝",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPost, projectsPath+"/"+p2.ProjectID+"/workflow", `{"requestId":"cite-single-start","checkpoints":true}`, http.StatusCreated)
	run2 := waitStopped(p2.ProjectID)
	if run2.Steps[0].Status != taskFailed {
		t.Fatalf("expected 1/3 single-source citation to fail gate, got %+v", run2.Steps[0])
	}
	if !strings.Contains(run2.Steps[0].Message, "第 4 行") || !strings.Contains(run2.Steps[0].Message, "待补") {
		t.Fatalf("expected single-source error to include line 4 and repair hint, got %q", run2.Steps[0].Message)
	}
}
