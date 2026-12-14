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
			if snap.Run != nil && snap.Run.Status != "RUNNING" && snap.Run.Status != "QUEUED" && snap.Run.Status != "CANCELLING" {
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

func TestWorkflowCitationGateAtomicity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub CLI script")
	}
	ctx := t.Context()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PROVENA_ALLOW_HOST_CLI_FALLBACK", "0")
	t.Setenv("PROVENA_CODEX_BIN", "")

	crossrefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "discarded-retry"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/discarded-retry","title":["Transient Percolation on Multiplex Graphs"],"container-title":["Chaos"],"published":{"date-parts":[[2025]]},"author":[{"given":"Grace","family":"Hopper"}],"abstract":"Percolation critical thresholds on multiplex graphs under random edge removal and degree-preserving null baselines."}}`))
		case strings.Contains(r.URL.Path, "final-accepted"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/final-accepted","title":["Spectral Synchronization Bounds in Complex Networks"],"container-title":["Nature Physics"],"published":{"date-parts":[[2026]]},"author":[{"given":"Emmy","family":"Noether"}],"abstract":"We establish spectral synchronization bounds and master stability thresholds in coupled complex networks."}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer crossrefSrv.Close()

	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "discarded-retry"):
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/discarded-retry","title":"Transient Percolation on Multiplex Graphs","publication_year":2025,"authorships":[{"author":{"display_name":"Grace Hopper"}}],"abstract_inverted_index":{"Percolation":[0],"critical":[1],"thresholds":[2],"on":[3],"multiplex":[4],"graphs.":[5]}}`))
		case strings.Contains(r.URL.Path, "final-accepted"):
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","publication_year":2026,"authorships":[{"author":{"display_name":"Emmy Noether"}}],"abstract_inverted_index":{"Spectral":[0],"synchronization":[1],"bounds":[2],"in":[3],"coupled":[4],"complex":[5],"networks.":[6]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer openAlexSrv.Close()

	downSrv := httptest.NewServer(http.NotFoundHandler())
	defer downSrv.Close()

	discardedKey := citationKey("10.1000/discarded-retry")
	acceptedKey := citationKey("10.1000/final-accepted")
	oldestSeedDOI := "10.1000/seed-oldest-000"
	oldestSeedKey := citationKey(oldestSeedDOI)

	stubDir := t.TempDir()
	fakeClaude := filepath.Join(stubDir, "claude")
	modeFile := filepath.Join(stubDir, "mode.txt")
	enteredFile := filepath.Join(stubDir, "entered.txt")
	releaseFile := filepath.Join(stubDir, "release.txt")
	if err := os.WriteFile(modeFile, []byte("fail_then_pass"), 0o644); err != nil {
		t.Fatal(err)
	}

	cliScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "claude-code 1.2.3"
  exit 0
fi
MODE=$(cat %q)
mkdir -p out

if [ -f .provena/STEP_CONTRACT.md ] && grep -q "制定论文大纲" .provena/STEP_CONTRACT.md; then
  cat <<'EOF' > out/deliverable.md
# 论文大纲

## 研究问题与核心主张
围绕复杂网络同步与渗流机制展开。
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":5,"result":"outline","usage":{"input_tokens":50,"output_tokens":25}}'
  exit 0
fi

if [ "$MODE" = "fail_then_pass" ]; then
  if echo "$@" | grep -q -- "--resume"; then
    rm -f out/discovered-citations.json out/blackboard-patch.json
    cat <<'EOF' > out/deliverable.md
# 复杂网络谱同步界限

## 摘要
本文研究耦合复杂网络同步阈值。

## 引言
早期网络拓扑基线已有奠基工作 [@%s]。最新谱分析建立了 coupled complex networks 的 spectral synchronization bounds [@%s]。

## 方法
设有效耦合常数为 K_eff，对照度保持零模型计算特征值谱。

## 结论
谱同步上界在多层网络中成立。
EOF
    cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
    cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_eff","meaning":"有效耦合强度"}]}
EOF
    echo '{"type":"system","subtype":"init","session_id":"ses_ftp","model":"claude-sonnet-4-6"}'
    echo '{"type":"result","session_id":"ses_ftp","num_turns":1,"duration_ms":10,"result":"repaired","usage":{"input_tokens":90,"output_tokens":50}}'
    exit 0
  fi
  cat <<'EOF' > out/deliverable.md
# 初稿尝试

## 摘要
待修订。

## 引言
Percolation critical thresholds on multiplex graphs govern collapse [@%s]，同时误引未登记键 [@ref-unverified-missing]。

## 方法
使用临时符号 K_leak。

## 结论
待修订。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/discarded-retry","title":"Transient Percolation on Multiplex Graphs","authors":["Grace Hopper"],"year":2025}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_leak","meaning":"失败尝试中的未提交符号"}]}
EOF
  echo '{"type":"system","subtype":"init","session_id":"ses_ftp","model":"claude-sonnet-4-6"}'
  echo '{"type":"result","session_id":"ses_ftp","num_turns":1,"duration_ms":10,"result":"draft","usage":{"input_tokens":100,"output_tokens":60}}'
  exit 0
fi

if [ "$MODE" = "multi_reject" ]; then
  cat <<'EOF' > out/deliverable.md
# 多轮拒绝稿

## 摘要
测试拒绝回滚。

## 引言
Percolation critical thresholds on multiplex graphs [@%s] 以及未核实键 [@ref-never-exists]。

## 方法
方法描述。

## 结论
结论描述。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/discarded-retry","title":"Transient Percolation on Multiplex Graphs","authors":["Grace Hopper"],"year":2025}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_multi_leak","meaning":"多轮失败后不得入库"}]}
EOF
  echo '{"type":"system","subtype":"init","session_id":"ses_mr","model":"claude-sonnet-4-6"}'
  echo '{"type":"result","session_id":"ses_mr","num_turns":1,"duration_ms":10,"result":"draft","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi

if [ "$MODE" = "script_reject" ]; then
  cat <<'EOF' > out/deliverable.md
# 脚本复验拦截稿

## 摘要
测试宿主 check_manuscript.py 拦截重复图号。

## 引言
Spectral synchronization bounds in coupled complex networks hold [@%s]。参见图 1。

## 方法
图 1：主实验拓扑结构

图 1：重复的图号定义

## 结论
结论。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_script_leak","meaning":"脚本拒绝后不得入库"}]}
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"draft","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi

if [ "$MODE" = "clean_manuscript" ]; then
  cat <<'EOF' > out/deliverable.md
# 正常稿件

## 摘要
摘要。

## 引言
Spectral synchronization bounds in coupled complex networks hold [@%s].

## 方法
方法。

## 结论
结论。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_clean","meaning":"有效耦合常数"}]}
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"ok","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi

if [ "$MODE" = "barrier_pass" ]; then
  echo "ready" > %q
  i=0
  while [ ! -f %q ] && [ $i -lt 300 ]; do
    sleep 0.02
    i=$((i + 1))
  done
  cat <<'EOF' > out/deliverable.md
# 并发屏障稿件

## 摘要
摘要。

## 引言
Spectral synchronization bounds in coupled complex networks hold [@%s].

## 方法
方法。

## 结论
结论。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"K_race","meaning":"并发冲突候选符号"}]}
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"ok","usage":{"input_tokens":80,"output_tokens":40}}'
  exit 0
fi

if [ "$MODE" = "readonly_turn" ]; then
  cat <<'EOF' > out/deliverable.md
已只读检索 Spectral synchronization bounds in coupled complex networks [@%s]，未修改正式数据。
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"Z_readonly","meaning":"只读入口禁止入库"}]}
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"ok","usage":{"input_tokens":60,"output_tokens":30}}'
  exit 0
fi

if [ "$MODE" = "readonly_review" ]; then
  cat <<'EOF' > out/deliverable.md
{"summary":"总体结构完整，Spectral synchronization bounds in coupled complex networks 已核对。","score":80,"recommendation":"REVISE","findings":[{"line":3,"severity":"minor","quote":"原始正文","finding":"建议补充边界说明","suggestion":"增加零模型对照描述"}]}
EOF
  cat <<'EOF' > out/discovered-citations.json
[{"doi":"10.1000/final-accepted","title":"Spectral Synchronization Bounds in Complex Networks","authors":["Emmy Noether"],"year":2026}]
EOF
  cat <<'EOF' > out/blackboard-patch.json
{"notation_table":[{"symbol":"Z_blind_review","meaning":"盲审入口禁止入库"}]}
EOF
  echo '{"type":"result","num_turns":1,"duration_ms":10,"result":"ok","usage":{"input_tokens":60,"output_tokens":30}}'
  exit 0
fi
exit 1
`, modeFile, oldestSeedKey, acceptedKey, discardedKey, discardedKey, acceptedKey, acceptedKey, enteredFile, releaseFile, acceptedKey, acceptedKey)
	if err := os.WriteFile(fakeClaude, []byte(cliScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVENA_CLAUDE_BIN", fakeClaude)

	dataDir := t.TempDir()
	repoAgentsDir := filepath.Join("..", "..", ".agents")

	openStack := func() (*Store, *ExecutorBridge, http.Handler) {
		t.Helper()
		st, err := Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		br, err := NewExecutorBridge(st, dataDir, repoAgentsDir, "http://127.0.0.1:18097")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		br.Quorum = literature.NewQuorumVerifierWithEndpoints(crossrefSrv.URL, openAlexSrv.URL, downSrv.URL, downSrv.URL)
		st.SetExecutorBridge(br)
		if _, err := br.CCSwitch.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
			ID:       "claude-atomic-gate",
			AppType:  ccswitch.AppClaude,
			Name:     "Claude Atomic Gate",
			BaseURL:  "http://127.0.0.1:19997",
			APIKey:   "test-token-atomic-112233",
			Model:    "claude-sonnet-4-6",
			AuthMode: ccswitch.AuthModeAPIKey,
		}); err != nil {
			_ = br.Close()
			_ = st.Close()
			t.Fatal(err)
		}
		h := NewHandler(st, nil, HandlerConfig{ExecutorBridge: br})
		return st, br, h
	}

	store, bridge, handler := openStack()
	defer func() {
		if bridge != nil {
			_ = bridge.Close()
		}
		if store != nil {
			_ = store.Close()
		}
	}()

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

	waitWorkflowStop := func(projectID string) WorkflowRun {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			res := callHTTP(http.MethodGet, projectsPath+"/"+projectID+"/workflow", "", http.StatusOK)
			var snap struct {
				Run *WorkflowRun `json:"run"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Run != nil && snap.Run.Status != "RUNNING" && snap.Run.Status != "QUEUED" && snap.Run.Status != "CANCELLING" {
				return *snap.Run
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for workflow to stop, last=%+v", snap.Run)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// 1. Fail-first then repair-pass on manuscript step with 130 seeded citations (>120 cap):
	//    only final accepted citation & blackboard patch are committed; workspace draft is not overwritten.
	p1, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-ftp-proj",
		Title:      "先失败后通过原子发布",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 130; i++ {
		doi := fmt.Sprintf("10.1000/seed-oldest-%03d", i)
		if _, _, err := store.saveCitation(ctx, p1.ProjectID, literature.Work{
			DOI:               doi,
			Title:             fmt.Sprintf("Seed Network Reference %03d", i),
			Year:              2020,
			VerificationScope: "metadata_only",
		}); err != nil {
			t.Fatal(err)
		}
	}
	draftDoc, err := store.saveWorkspaceDocument(ctx, p1.ProjectID, "paper/main.md", "", "# 作者正在编辑的草稿\n\n不应被自动覆盖。\n")
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+p1.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+p1.ProjectID+"/workflow", `{"requestId":"ftp-start","checkpoints":false,"throughStep":"manuscript"}`, http.StatusCreated)
	runFTP := waitWorkflowStop(p1.ProjectID)
	if runFTP.Status != workflowRangeCompleted || runFTP.Steps[1].Status != taskSucceeded || runFTP.Steps[1].ArtifactID == "" {
		t.Fatalf("expected manuscript step SUCCEEDED at throughStep=manuscript boundary, got %+v", runFTP)
	}

	allCites1, err := store.listCitations(ctx, p1.ProjectID, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(allCites1) != 131 {
		t.Fatalf("expected 130 + 1 = 131 citations (discarded-retry excluded), got %d", len(allCites1))
	}
	if _, err := store.getCitation(ctx, p1.ProjectID, "10.1000/discarded-retry"); err == nil {
		t.Fatal("discarded citation from failed first attempt must NOT be committed")
	}
	finalCite, err := store.getCitation(ctx, p1.ProjectID, "10.1000/final-accepted")
	if err != nil {
		t.Fatalf("expected final accepted citation committed: %v", err)
	}
	if finalCite.VerificationScope != literature.AlignmentNoObviousMismatch || finalCite.AuthorConfirmed {
		t.Fatalf("unexpected verification scope or authorConfirmed on final citation: %+v", finalCite)
	}
	bb1, _, bbSHA1, err := store.loadProjectBlackboard(ctx, p1.ProjectID)
	if err != nil || bbSHA1 == "" || len(bb1.NotationTable) != 1 || bb1.NotationTable[0].Symbol != "K_eff" {
		t.Fatalf("expected only K_eff committed to blackboard (no K_leak), got sha=%s bb=%+v err=%v", bbSHA1, bb1, err)
	}
	var dbBlackboardSHA string
	if err := store.db.QueryRowContext(ctx, `SELECT COALESCE(blackboard_sha256, '') FROM projects WHERE project_id = ?`, p1.ProjectID).Scan(&dbBlackboardSHA); err != nil || dbBlackboardSHA != bbSHA1 {
		t.Fatalf("expected projects.blackboard_sha256=%s, got %q (err=%v)", bbSHA1, dbBlackboardSHA, err)
	}
	curDraft, err := store.workspaceFile(ctx, p1.ProjectID, "paper/main.md")
	if err != nil || curDraft.VersionID != draftDoc.VersionID {
		t.Fatalf("workflow step completion must not overwrite user's active workspace manuscript: got %+v want %s", curDraft, draftDoc.VersionID)
	}

	// 2. Multi-round rejection (repair exhausted): zero citations, zero blackboard mutations, diagnostic retained.
	if err := os.WriteFile(modeFile, []byte("multi_reject"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-mr-proj",
		Title:      "多轮拒绝回滚",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+p2.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+p2.ProjectID+"/workflow", `{"requestId":"mr-start","checkpoints":false}`, http.StatusCreated)
	runMR := waitWorkflowStop(p2.ProjectID)
	if runMR.Status != workflowPaused || runMR.PauseReason != "SMART_PAUSE_REPAIR_FAILED" || runMR.Steps[1].ArtifactID != "" {
		t.Fatalf("expected SMART_PAUSE_REPAIR_FAILED with empty artifact, got %+v", runMR)
	}
	cites2, _ := store.listCitations(ctx, p2.ProjectID, 0, -1)
	if len(cites2) != 0 {
		t.Fatalf("expected 0 committed citations after multi-round rejection, got %+v", cites2)
	}
	bb2, _, bbSHA2, _ := store.loadProjectBlackboard(ctx, p2.ProjectID)
	if bbSHA2 != "" || len(bb2.NotationTable) != 0 {
		t.Fatalf("expected untouched empty blackboard after multi-round rejection, got sha=%s bb=%+v", bbSHA2, bb2)
	}
	execRuns2, _ := store.listExecutorRuns(ctx, p2.ProjectID, 10)
	if len(execRuns2) == 0 || execRuns2[0].GateStatus != "failed" || execRuns2[0].VerifiedNewDOIs != 1 {
		t.Fatalf("expected failed executor_runs diagnostic to retain screened candidate count=1, got %+v", execRuns2)
	}

	// 3. Host check_manuscript.py script rejection (duplicate figure captions) AND missing Python component rejection.
	if _, hasPy := bridge.resolveAuditPython(); hasPy {
		if err := os.WriteFile(modeFile, []byte("script_reject"), 0o644); err != nil {
			t.Fatal(err)
		}
		p3, _, err := store.createProject(ctx, createProjectInput{
			RequestID:  "atomic-script-proj",
			Title:      "宿主脚本拒绝",
			TemplateID: "paper",
		})
		if err != nil {
			t.Fatal(err)
		}
		callHTTP(http.MethodPatch, projectsPath+"/"+p3.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
		callHTTP(http.MethodPost, projectsPath+"/"+p3.ProjectID+"/workflow", `{"requestId":"script-start","checkpoints":false}`, http.StatusCreated)
		runScript := waitWorkflowStop(p3.ProjectID)
		if runScript.Steps[1].Status != taskFailed || !strings.Contains(runScript.Steps[1].Message, "duplicate_caption") {
			t.Fatalf("expected host check_manuscript.py duplicate_caption rejection, got %+v", runScript.Steps[1])
		}
		cites3, _ := store.listCitations(ctx, p3.ProjectID, 0, -1)
		_, _, bbSHA3, _ := store.loadProjectBlackboard(ctx, p3.ProjectID)
		if len(cites3) != 0 || bbSHA3 != "" {
			t.Fatalf("script-rejected run must publish nothing: cites=%d bbSHA=%s", len(cites3), bbSHA3)
		}
	}

	if err := os.WriteFile(modeFile, []byte("clean_manuscript"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge.AuditPython = func() (string, bool) { return "", false }
	pNoPy, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-nopy-proj",
		Title:      "缺少宿主复验组件",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+pNoPy.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+pNoPy.ProjectID+"/workflow", `{"requestId":"nopy-start","checkpoints":false}`, http.StatusCreated)
	runNoPy := waitWorkflowStop(pNoPy.ProjectID)
	bridge.AuditPython = nil
	if runNoPy.Steps[1].Status != taskFailed || !strings.Contains(runNoPy.Steps[1].Message, "Python 3") {
		t.Fatalf("expected missing Python component to fail host audit cleanly, got %+v", runNoPy.Steps[1])
	}
	citesNoPy, _ := store.listCitations(ctx, pNoPy.ProjectID, 0, -1)
	if len(citesNoPy) != 0 {
		t.Fatalf("missing-component failure must not commit citations: %+v", citesNoPy)
	}

	// 4. Concurrent blackboard modification -> rolls back candidate citations & blackboard, transitions out of RUNNING into PAUSED.
	_ = os.Remove(enteredFile)
	_ = os.Remove(releaseFile)
	if err := os.WriteFile(modeFile, []byte("barrier_pass"), 0o644); err != nil {
		t.Fatal(err)
	}
	pRace, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-race-proj",
		Title:      "并发修改黑板冲突",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	initBBDoc, err := store.saveProjectBlackboard(ctx, pRace.ProjectID, ManuscriptBlackboard{
		NotationTable: []NotationEntry{{Symbol: "N", Meaning: "初始节点数"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+pRace.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	callHTTP(http.MethodPost, projectsPath+"/"+pRace.ProjectID+"/workflow", `{"requestId":"race-start","checkpoints":false}`, http.StatusCreated)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(enteredFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for CLI to enter barrier_pass")
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Author concurrently updates project blackboard while task is running!
	userBBDoc, err := store.saveProjectBlackboard(ctx, pRace.ProjectID, ManuscriptBlackboard{
		NotationTable: []NotationEntry{
			{Symbol: "N", Meaning: "初始节点数"},
			{Symbol: "E", Meaning: "作者并发新增边数"},
		},
	})
	if err != nil || userBBDoc.SHA256 == initBBDoc.SHA256 {
		t.Fatalf("failed to save concurrent blackboard update: %v", err)
	}
	if err := os.WriteFile(releaseFile, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRace := waitWorkflowStop(pRace.ProjectID)
	if runRace.Status != workflowPaused || runRace.PauseReason != "BLACKBOARD_BASE_CONFLICT" {
		t.Fatalf("expected workflow PAUSED with BLACKBOARD_BASE_CONFLICT, got %+v", runRace)
	}
	if runRace.Steps[1].Status != taskFailed || runRace.Steps[1].ArtifactID != "" {
		t.Fatalf("expected conflicting step FAILED with no formal artifact (not left RUNNING), got %+v", runRace.Steps[1])
	}
	var runningTasks int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE project_id = ? AND status IN ('RUNNING', 'CANCELLING')`, pRace.ProjectID).Scan(&runningTasks); err != nil || runningTasks != 0 {
		t.Fatalf("expected 0 RUNNING tasks after blackboard conflict, got %d (err=%v)", runningTasks, err)
	}
	citesRace, _ := store.listCitations(ctx, pRace.ProjectID, 0, -1)
	if len(citesRace) != 0 {
		t.Fatalf("expected 0 citations committed when blackboard base conflicted, got %+v", citesRace)
	}
	bbAfterRace, _, shaAfterRace, _ := store.loadProjectBlackboard(ctx, pRace.ProjectID)
	if shaAfterRace != userBBDoc.SHA256 || len(bbAfterRace.NotationTable) != 2 || bbAfterRace.NotationTable[1].Symbol != "E" {
		t.Fatalf("expected author's concurrent blackboard preserved intact, got sha=%s bb=%+v", shaAfterRace, bbAfterRace)
	}

	// 5. Last-moment cancellation wins over passing gate candidate, and state survives Store restart.
	_ = os.Remove(enteredFile)
	_ = os.Remove(releaseFile)
	pCancel, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-cancel-proj",
		Title:      "末刻取消优先",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPatch, projectsPath+"/"+pCancel.ProjectID+"/hitl-mode", `{"hitlMode":"gate-auto"}`, http.StatusOK)
	startCancelRes := callHTTP(http.MethodPost, projectsPath+"/"+pCancel.ProjectID+"/workflow", `{"requestId":"cancel-start","checkpoints":false}`, http.StatusCreated)
	var startedCancel WorkflowRun
	if err := json.Unmarshal(startCancelRes.Body.Bytes(), &startedCancel); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(enteredFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for CLI to enter cancel barrier")
		}
		time.Sleep(15 * time.Millisecond)
	}
	curSnapRes := callHTTP(http.MethodGet, projectsPath+"/"+pCancel.ProjectID+"/workflow", "", http.StatusOK)
	var curSnap struct {
		Run *WorkflowRun `json:"run"`
	}
	_ = json.Unmarshal(curSnapRes.Body.Bytes(), &curSnap)
	callHTTP(http.MethodPost, projectsPath+"/"+pCancel.ProjectID+"/workflow/cancel",
		fmt.Sprintf(`{"requestId":"cancel-now","runId":%q,"expectedRevision":%d}`, curSnap.Run.RunID, curSnap.Run.Revision),
		http.StatusOK)
	_ = os.WriteFile(releaseFile, []byte("go"), 0o644)
	runCancelled := waitWorkflowStop(pCancel.ProjectID)
	if runCancelled.Status != "CANCELLED" {
		t.Fatalf("expected CANCELLED to win against passing candidate, got %+v", runCancelled)
	}
	citesCancel, _ := store.listCitations(ctx, pCancel.ProjectID, 0, -1)
	_, _, bbSHACancel, _ := store.loadProjectBlackboard(ctx, pCancel.ProjectID)
	if len(citesCancel) != 0 || bbSHACancel != "" {
		t.Fatalf("cancelled run must commit 0 citations and no blackboard changes: cites=%d sha=%s", len(citesCancel), bbSHACancel)
	}

	// Also test exact SQLite CANCELLING-vs-SUCCEEDED commit race inside finishTask with a valid candidate.
	pCancelRace, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-cancel-race-proj",
		Title:      "finishTask 末刻 CANCELLING 竞争",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	raceRunID := "run-cancel-race-1"
	raceTaskID := "task-cancel-race-1"
	nowTS := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO workflow_runs
		(run_id, project_id, workflow_key, revision, status, checkpoints, step_no, range_start, range_end, evidence_json, options_json, step_models_json, created_at)
		VALUES (?, ?, ?, 2, 'CANCELLING', 0, 0, 0, -1, '[]', '{}', '{}', ?)`,
		raceRunID, pCancelRace.ProjectID, paperWorkflow, nowTS); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO tasks
		(project_id, task_id, instruction, status, revision, created_at, workflow_run_id, workflow_step)
		VALUES (?, ?, '撰写论文稿件', 'CANCELLING', 2, ?, ?, 0)`,
		pCancelRace.ProjectID, raceTaskID, nowTS, raceRunID); err != nil {
		t.Fatal(err)
	}
	raceBB := ManuscriptBlackboard{NotationTable: []NotationEntry{{Symbol: "Q_cancel", Meaning: "已取消不应入库"}}}
	if err := store.finishTask(ctx, pCancelRace.ProjectID, Task{
		TaskID:        raceTaskID,
		Revision:      1,
		workflowRunID: raceRunID,
		workflowStep:  0,
	}, taskSucceeded, "", taskResult{
		markdown: "# 已通过门禁但遭遇末刻取消\n",
		candidate: &workflowCandidate{
			works:      []literature.Work{{DOI: "10.1000/final-accepted", Title: "Should Not Commit"}},
			blackboard: &raceBB,
		},
	}); err != nil {
		t.Fatal(err)
	}
	citesCancelRace, _ := store.listCitations(ctx, pCancelRace.ProjectID, 0, -1)
	_, _, bbSHACancelRace, _ := store.loadProjectBlackboard(ctx, pCancelRace.ProjectID)
	if len(citesCancelRace) != 0 || bbSHACancelRace != "" {
		t.Fatalf("CANCELLING race in finishTask must skip commitWorkflowCandidate: cites=%d sha=%s", len(citesCancelRace), bbSHACancelRace)
	}

	// Verify durability across Store restart.
	_ = bridge.Close()
	_ = store.Close()
	store, bridge, handler = openStack()
	cites1Reload, _ := store.listCitations(ctx, p1.ProjectID, 0, -1)
	_, _, shaRaceReload, _ := store.loadProjectBlackboard(ctx, pRace.ProjectID)
	if len(cites1Reload) != 131 || shaRaceReload != userBBDoc.SHA256 {
		t.Fatalf("state changed unexpectedly after restart: p1 cites=%d pRace bbSHA=%s", len(cites1Reload), shaRaceReload)
	}

	// 6. Non-workflow read-only paths (Copilot conversation & blind manuscript review) never publish citations or blackboard.
	pRO, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "atomic-ro-proj",
		Title:      "非工作流只读隔离",
		TemplateID: "paper",
	})
	if err != nil {
		t.Fatal(err)
	}
	roDoc, err := store.saveWorkspaceDocument(ctx, pRO.ProjectID, "paper/draft.md", "", "# 摘要\n\n原始正文内容。\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modeFile, []byte("readonly_turn"), 0o644); err != nil {
		t.Fatal(err)
	}
	callHTTP(http.MethodPost, projectsPath+"/"+pRO.ProjectID+"/turns", `{"requestId":"ro-turn-1","text":"请只读检查当前草稿"}`, http.StatusAccepted)
	deadline = time.Now().Add(8 * time.Second)
	for {
		turns, err := store.listTurns(ctx, pRO.ProjectID, 0, 5)
		if err == nil && len(turns) > 0 && turns[0].Status == "COMPLETED" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for read-only conversation turn, got %+v", turns)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.WriteFile(modeFile, []byte("readonly_review"), 0o644); err != nil {
		t.Fatal(err)
	}
	revRes := callHTTP(http.MethodPost, projectsPath+"/"+pRO.ProjectID+"/files/versions/"+roDoc.VersionID+"/reviews", `{"target":"顶刊盲审","waiveAdversarial":true}`, http.StatusAccepted)
	var revCreated struct {
		ReviewID string `json:"reviewId"`
	}
	_ = json.Unmarshal(revRes.Body.Bytes(), &revCreated)
	deadline = time.Now().Add(8 * time.Second)
	for {
		rCheck := callHTTP(http.MethodGet, projectsPath+"/"+pRO.ProjectID+"/files/versions/"+roDoc.VersionID+"/reviews", "", http.StatusOK)
		if strings.Contains(rCheck.Body.String(), `"SUCCEEDED"`) {
			break
		}
		if strings.Contains(rCheck.Body.String(), `"FAILED"`) {
			t.Fatalf("blind review failed unexpectedly: %s", rCheck.Body.String())
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for blind review %s: %s", revCreated.ReviewID, rCheck.Body.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	citesRO, _ := store.listCitations(ctx, pRO.ProjectID, 0, -1)
	bbRO, _, bbSHARO, _ := store.loadProjectBlackboard(ctx, pRO.ProjectID)
	if len(citesRO) != 0 || bbSHARO != "" || len(bbRO.NotationTable) != 0 {
		t.Fatalf("read-only Copilot/blind-review must NEVER publish citations or blackboard: cites=%+v sha=%s bb=%+v", citesRO, bbSHARO, bbRO)
	}
}
