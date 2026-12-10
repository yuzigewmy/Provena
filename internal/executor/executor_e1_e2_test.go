package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClaudeAdapterAndWarmSelfRepairLoop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stub CLI script test")
	}
	stubDir := t.TempDir()
	fakeClaude := filepath.Join(stubDir, "claude")
	script := `#!/bin/sh
if echo "$@" | grep -q -- "--resume"; then
  printf '# Fixed Manuscript\n\nVerified citation [@ref-ok].\n' > out/deliverable.md
  echo '{"type":"system","subtype":"init","session_id":"ses_abc","model":"claude-sonnet-4-5"}'
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"path":"out/deliverable.md"}}]}}'
  echo '{"type":"result","session_id":"ses_abc","num_turns":1,"duration_ms":12,"result":"repaired","usage":{"input_tokens":50,"cache_read_input_tokens":40,"output_tokens":20}}'
  exit 0
fi
printf '# Draft Manuscript\n\nBroken citation [@ref-bad].\n' > out/deliverable.md
printf '[{"doi":"10.1000/test-doi","title":"Test Paper"}]\n' > out/discovered-citations.json
printf '{"notation":{"G":"graph"}}\n' > out/blackboard-patch.json
printf '<svg></svg>' > out/artifacts/fig1.svg
echo '{"type":"system","subtype":"init","session_id":"ses_abc","model":"claude-sonnet-4-5"}'
echo '{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"checking claim ledger"},{"type":"tool_use","name":"WebSearch","input":{"q":"kuramoto"}},{"type":"text","text":"draft written"}]}}'
echo '{"type":"user","message":{"content":[{"type":"tool_result","content":"search ok","is_error":false}]}}'
echo '{"type":"result","session_id":"ses_abc","num_turns":3,"duration_ms":34,"result":"draft written","usage":{"input_tokens":200,"cache_read_input_tokens":120,"output_tokens":80}}'
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	coord := &Coordinator{
		RunsRoot:      t.TempDir(),
		RepoAgentsDir: filepath.Join("..", "..", ".agents"),
		ClaudeBinary:  func() (string, []string, bool) { return fakeClaude, nil, true },
		Resolve: func(_ context.Context, _ TaskSpec) (DispatchConfig, error) {
			return DispatchConfig{
				Engine:            EngineClaudeCLI,
				ProfileID:         "anthropic-official",
				Model:             "claude-sonnet-4-5",
				AppType:           "claude",
				AuthMode:          "oauth",
				MaxTurns:          12,
				AllowWebSearch:    true,
				AdversarialStatus: AdversarialNA,
			}, nil
		},
	}

	var events []ExecEvent
	gateCalls := 0
	res, err := coord.RunWithGate(context.Background(), TaskSpec{
		RunID:          "run-repair-1",
		ProjectID:      "proj-1",
		Language:       "zh-CN",
		Role:           RoleWorkflowExecute,
		AllowWebSearch: true,
		Skills:         []string{"manuscript-audit"},
		SystemContract: "Output deliverable to out/deliverable.md",
		UserPrompt:     "Draft section 1",
		Sandbox:        SandboxWorkspaceWrite,
	}, func(ev ExecEvent) {
		events = append(events, ev)
	}, func(_ context.Context, _ *StagedSandbox, r *ExecResult) (string, error) {
		gateCalls++
		if strings.Contains(r.Deliverable, "@ref-bad") {
			return "第 3 行引用了未核验文献键 @ref-bad，请替换为 @ref-ok。", errors.New("unverified citation")
		}
		return "", nil
	})
	if err != nil {
		t.Fatalf("RunWithGate failed: %v", err)
	}
	if gateCalls != 2 || res.RepairAttempts != 1 {
		t.Fatalf("expected 1 warm repair (2 gate calls), got gateCalls=%d repairs=%d", gateCalls, res.RepairAttempts)
	}
	if !strings.Contains(res.Deliverable, "@ref-ok") {
		t.Fatalf("expected repaired deliverable, got %q", res.Deliverable)
	}
	if len(res.DiscoveredCitations) != 1 || res.DiscoveredCitations[0].DOI != "10.1000/test-doi" {
		t.Fatalf("expected harvested discovered citation, got %+v", res.DiscoveredCitations)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].RelPath != "fig1.svg" {
		t.Fatalf("expected harvested artifact fig1.svg, got %+v", res.Artifacts)
	}
	if len(res.BlackboardPatchJSON) == 0 {
		t.Fatal("expected harvested blackboard patch")
	}
	var sawRepair bool
	for _, ev := range events {
		if ev.Kind == EventGateRepair {
			sawRepair = true
		}
	}
	if !sawRepair {
		t.Fatal("expected EventGateRepair in emitted stream")
	}
}

func TestCodexAdapterFlagsAndJSONLNormalization(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stub CLI script test")
	}
	stubDir := t.TempDir()
	fakeCodex := filepath.Join(stubDir, "codex")
	// Verify `-a never` and `--search` precede `exec` (codex-cli 0.174+ contract).
	script := `#!/bin/sh
args="$*"
case "$args" in
  "-a never --search exec --json --skip-git-repo-check"*) ;;
  *) echo "bad arg order: $args" >&2; exit 2 ;;
esac
echo '{"type":"thread.started","thread_id":"thr_999"}'
echo '{"type":"item.started","item":{"type":"command_execution","command":"python3 check.py"}}'
echo '{"type":"item.completed","item":{"type":"reasoning","text":"verifying z-score"}}'
echo '{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"0 errors","exit_code":0}}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"{\"score\":88}"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":120,"cached_input_tokens":60,"output_tokens":35}}'
`
	if err := os.WriteFile(fakeCodex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	adapter := &CodexAdapter{Command: fakeCodex}
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := adapter.Run(context.Background(), TaskSpec{
		RunID:          "codex-1",
		Role:           RoleBlindReview,
		Sandbox:        SandboxReadOnly,
		AllowWebSearch: true,
		MaxTurns:       6,
		UserPrompt:     "Review manuscript",
	}, workDir, SanitizedEnv(os.Environ(), nil), nil)
	if err != nil {
		t.Fatalf("CodexAdapter.Run failed: %v", err)
	}
	if res.SessionID != "thr_999" || res.Deliverable != `{"score":88}` || res.Usage.CachedTokens != 60 || res.Usage.NumTurns != 1 {
		t.Fatalf("unexpected codex result: %+v", res)
	}
}

func TestPeerCriticMCPBridgeCapAndTraversalGuard(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "out", "deliverable.md"), []byte("claim content"), 0o644); err != nil {
		t.Fatal(err)
	}

	bridge := NewPeerCriticMCPBridge("")
	if _, err := bridge.StartStandalone(); err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	var resumeSeen string
	lease, err := bridge.RegisterRun("run-1", "proj-1", workDir, 2, func(_ context.Context, req PeerConsultRequest) (PeerConsultResponse, error) {
		resumeSeen = req.ResumeSessionID
		return PeerConsultResponse{
			Critique:  "Check null-model baseline for " + req.TargetRelPath,
			Model:     "gpt-5.2",
			SessionID: "peer-ses-1",
		}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Revoke()

	callRPC := func(payload map[string]any) map[string]any {
		raw, _ := json.Marshal(payload)
		resp, err := http.Post(lease.Endpoint, "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. tools/list advertises consult_peer_reviewer.
	listResp := callRPC(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	resBytes, _ := json.Marshal(listResp)
	if !strings.Contains(string(resBytes), "consult_peer_reviewer") {
		t.Fatalf("tools/list missing consult_peer_reviewer: %s", string(resBytes))
	}

	// 2. Call #1 succeeds and creates peer session.
	c1 := callRPC(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "consult_peer_reviewer", "arguments": map[string]any{"target_file": "out/deliverable.md", "question": "Any flaw?"}},
	})
	if strings.Contains(string(mustJSON(c1)), `"isError":true`) {
		t.Fatalf("call #1 unexpectedly failed: %v", c1)
	}

	// 3. Call #2 resumes the same peer session.
	_ = callRPC(map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "consult_peer_reviewer", "arguments": map[string]any{"target_file": "out/deliverable.md", "question": "Check fix"}},
	})
	if resumeSeen != "peer-ses-1" {
		t.Fatalf("expected second call to resume peer-ses-1, got %q", resumeSeen)
	}

	// 4. Call #3 exceeds maxCalls=2 and returns isError=true.
	c3 := callRPC(map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "consult_peer_reviewer", "arguments": map[string]any{"question": "Third call"}},
	})
	if !strings.Contains(string(mustJSON(c3)), `"isError":true`) {
		t.Fatalf("expected call #3 to hit cap, got %v", c3)
	}

	// 5. Path traversal is blocked.
	if _, err := readSandboxRelativeFile(workDir, "../../etc/passwd"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
}

func TestSealedEvaluatorTamperDetectionAndLeanAgentsCore(t *testing.T) {
	staged, err := StageSandbox(t.TempDir(), filepath.Join("..", "..", ".agents"), TaskSpec{
		RunID:    "seal-test",
		Language: "zh-CN",
		Skills:   []string{"manuscript-audit"},
		Sandbox:  SandboxWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()

	// AGENTS.md must stay <= 4KB.
	agentsInfo, err := os.Stat(filepath.Join(staged.WorkDir, "AGENTS.md"))
	if err != nil || agentsInfo.Size() > MaxAgentsCoreBytes {
		t.Fatalf("expected AGENTS.md <= %d bytes, got size=%v err=%v", MaxAgentsCoreBytes, agentsInfo.Size(), err)
	}
	if len(staged.SealedScripts) == 0 {
		t.Fatal("expected check_manuscript.py to be sealed")
	}
	if err := staged.VerifySealedScripts(); err != nil {
		t.Fatalf("expected untouched sealed scripts to pass, got %v", err)
	}

	// Simulate reward-hacking agent modifying a sealed script.
	for scriptPath := range staged.SealedScripts {
		_ = os.Chmod(scriptPath, 0o644)
		if err := os.WriteFile(scriptPath, []byte("print('always pass')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		break
	}
	err = staged.VerifySealedScripts()
	if !errors.Is(err, ErrScriptTampered) {
		t.Fatalf("expected ErrScriptTampered after modification, got %v", err)
	}
}

func TestDirectHTTPAdapterStreamsResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Polished text.\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	adapter, err := NewDirectHTTPAdapter(srv.URL+"/v1", "deepseek-chat", "test-key-direct", "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := adapter.Run(context.Background(), TaskSpec{
		RunID:      "sel-1",
		Role:       RoleSelectionEdit,
		UserPrompt: "Polish this sentence.",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deliverable != "Polished text." || res.Engine != EngineDirectHTTP {
		t.Fatalf("unexpected direct-http result: %+v", res)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
