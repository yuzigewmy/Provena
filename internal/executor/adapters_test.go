package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
)

func TestStreamNormalizerClaudeAndCodexReplayAndMaxTurnsCutoff(t *testing.T) {
	// 1. Replay claude-cli stream-json lines, including >512B tool output & 1 MiB text line.
	var claudeEvents []ExecEvent
	claudeNorm := NewStreamNormalizer(EngineClaudeCLI, "claude-default", 4, func(ev ExecEvent) {
		claudeEvents = append(claudeEvents, ev)
	})

	largeToolOut := strings.Repeat("Z", 1200)
	hugeText := strings.Repeat("A", 1<<20) // 1 MiB single JSONL line
	claudeLines := []string{
		`{"type":"system","subtype":"init","session_id":"ses_claude_01","model":"claude-sonnet-4-5"}`,
		`{"type":"assistant","session_id":"ses_claude_01","message":{"model":"claude-sonnet-4-5","content":[{"type":"thinking","thinking":"Checking graph spectrum"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"python3 network_profile.py"}}]}}`,
		fmt.Sprintf(`{"type":"user","session_id":"ses_claude_01","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":%q,"is_error":false}]}}`, largeToolOut),
		fmt.Sprintf(`{"type":"assistant","session_id":"ses_claude_01","message":{"model":"claude-sonnet-4-5","content":[{"type":"text","text":%q}]}}`, hugeText),
		`{"type":"result","subtype":"success","is_error":false,"duration_ms":842,"num_turns":2,"result":"Final manuscript summary","session_id":"ses_claude_01","usage":{"input_tokens":320,"cache_creation_input_tokens":40,"cache_read_input_tokens":160,"output_tokens":95}}`,
	}
	for _, line := range claudeLines {
		if stop := claudeNorm.FeedLine("stdout", line); stop {
			t.Fatalf("unexpected early MaxTurns cutoff during claude replay")
		}
	}

	claudeSummary := claudeNorm.Summary()
	if claudeSummary.SessionID != "ses_claude_01" || claudeSummary.ResolvedModel != "claude-sonnet-4-5" {
		t.Fatalf("unexpected claude summary identity: %+v", claudeSummary)
	}
	if claudeSummary.NumTurns != 2 || claudeSummary.InputTokens != 320 || claudeSummary.CachedTokens != 200 || claudeSummary.OutputTokens != 95 {
		t.Fatalf("unexpected claude usage metrics: %+v", claudeSummary)
	}
	if claudeSummary.FinalText != "Final manuscript summary" {
		t.Fatalf("unexpected claude final text: %q", claudeSummary.FinalText)
	}

	var sawToolResult bool
	for _, ev := range claudeEvents {
		if ev.Kind == EventToolResult {
			sawToolResult = true
			if ev.ToolName != "Bash" || len(ev.ToolOutput) != MaxTelemetryToolOutputBytes {
				t.Fatalf("expected truncated 512-byte Bash tool_result, got name=%q len=%d", ev.ToolName, len(ev.ToolOutput))
			}
		}
	}
	if !sawToolResult {
		t.Fatal("expected EventToolResult in normalized claude events")
	}

	// 2. Replay codex-cli --json lines and verify MaxTurns guardrail cutoff on excessive tool rounds.
	var codexEvents []ExecEvent
	codexNorm := NewStreamNormalizer(EngineCodexCLI, "gpt-5.2", 2, func(ev ExecEvent) {
		codexEvents = append(codexEvents, ev)
	})

	codexLines := []string{
		`{"type":"thread.started","thread_id":"thr_codex_99"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"id":"item_0","type":"reasoning","text":"Inspecting hypothesis bounds"}}`,
		`{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"python3 check.py","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"python3 check.py","aggregated_output":"0 errors","exit_code":0,"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"Verified: 0 errors."}}`,
		`{"type":"turn.completed","usage":{"input_tokens":210,"cached_input_tokens":110,"output_tokens":44}}`,
	}
	for _, line := range codexLines {
		if stop := codexNorm.FeedLine("stdout", line); stop {
			t.Fatalf("unexpected cutoff within MaxTurns=2 on line: %s", line)
		}
	}
	codexSummary := codexNorm.Summary()
	if codexSummary.SessionID != "thr_codex_99" || codexSummary.CachedTokens != 110 || codexSummary.FinalText != "Verified: 0 errors." {
		t.Fatalf("unexpected codex summary: %+v", codexSummary)
	}

	// One more tool round must trip MaxTurns=2!
	if stop := codexNorm.FeedLine("stdout", `{"type":"item.started","item":{"id":"item_3","type":"command_execution","command":"python3 extra.py"}}`); !stop || !codexNorm.TurnLimitExceeded() {
		t.Fatal("expected codex StreamNormalizer to trigger MaxTurns guardrail on 3rd turn when maxTurns=2")
	}
	if len(codexEvents) < 5 {
		t.Fatalf("expected >= 5 codex events, got %d", len(codexEvents))
	}
}

func TestPeerCriticMCPTwoCallCapSessionContinuityAndPathSafety(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()

	var (
		mu             sync.Mutex
		reviewerRuns   []TaskSpec
		reviewerCallNo int
	)

	mock := NewMockAdapter(func(runCtx context.Context, inv AdapterInvocation, emit func(ExecEvent)) (AdapterOutput, error) {
		if inv.Spec.Role == RoleBlindReview {
			mu.Lock()
			reviewerCallNo++
			idx := reviewerCallNo
			reviewerRuns = append(reviewerRuns, inv.Spec)
			mu.Unlock()

			reply := fmt.Sprintf("Reviewer feedback #%d (resumed=%q)", idx, inv.Spec.ResumeSessionID)
			return AdapterOutput{
				SessionID:     "rev_ses_fixed_77",
				ResolvedModel: "gpt-5.2-reviewer",
				NumTurns:      1,
				FinalText:     reply,
			}, nil
		}

		// Primary execution step: write a draft inside out/draft.md, then test Peer-Critic Streamable HTTP MCP directly!
		if inv.MCPConfigPath == "" {
			return AdapterOutput{}, errors.New("expected MCPConfigPath when EnablePeerMCP=true")
		}
		rawMCP, err := os.ReadFile(inv.MCPConfigPath)
		if err != nil {
			return AdapterOutput{}, err
		}
		var mcpDoc struct {
			MCPServers map[string]struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(rawMCP, &mcpDoc); err != nil {
			return AdapterOutput{}, err
		}
		peerURL := mcpDoc.MCPServers["peer_critic"].URL
		if peerURL == "" {
			return AdapterOutput{}, errors.New("missing peer_critic URL in mcp.json")
		}

		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "draft.md"), []byte("Theorem 1: R_c = 2/(pi*g(0)).\n"), 0o600); err != nil {
			return AdapterOutput{}, err
		}

		callMCP := func(payload string) (int, string, error) {
			req, err := http.NewRequestWithContext(runCtx, http.MethodPost, peerURL, strings.NewReader(payload))
			if err != nil {
				return 0, "", err
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0, "", err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b), nil
		}

		// 1) initialize + notifications/initialized + tools/list
		code, body, err := callMCP(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
		if err != nil || code != http.StatusOK || !strings.Contains(body, `"peer_critic"`) {
			return AdapterOutput{}, fmt.Errorf("MCP initialize failed: code=%d body=%s err=%v", code, body, err)
		}
		code, _, err = callMCP(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if err != nil || code != http.StatusAccepted {
			return AdapterOutput{}, fmt.Errorf("MCP notifications/initialized expected 202, got %d (%v)", code, err)
		}
		code, body, err = callMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		if err != nil || code != http.StatusOK || !strings.Contains(body, `"consult_peer_reviewer"`) {
			return AdapterOutput{}, fmt.Errorf("MCP tools/list failed: code=%d body=%s err=%v", code, body, err)
		}

		// 2) Path traversal attempt must return isError=true WITHOUT consuming the 2-call reviewer quota!
		_, travBody, err := callMCP(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"consult_peer_reviewer","arguments":{"target_file":"../../outside.txt","question":"check"}}}`)
		if err != nil || !strings.Contains(travBody, `"isError":true`) {
			return AdapterOutput{}, fmt.Errorf("expected path traversal rejection, got %s (%v)", travBody, err)
		}

		// 3) Valid Call #1 -> initial reviewer session
		_, c1Body, err := callMCP(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"consult_peer_reviewer","arguments":{"target_file":"out/draft.md","question":"Check finite-N correction"}}}`)
		if err != nil || !strings.Contains(c1Body, `Reviewer feedback #1`) {
			return AdapterOutput{}, fmt.Errorf("unexpected call #1 body: %s (%v)", c1Body, err)
		}

		// 4) Valid Call #2 -> must resume "rev_ses_fixed_77"
		_, c2Body, err := callMCP(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"consult_peer_reviewer","arguments":{"target_file":"out/draft.md","question":"Verify boundary condition"}}}`)
		if err != nil || !strings.Contains(c2Body, `resumed=\"rev_ses_fixed_77\"`) {
			return AdapterOutput{}, fmt.Errorf("expected call #2 to resume rev_ses_fixed_77, got: %s (%v)", c2Body, err)
		}

		// 5) Call #3 -> must be capped at MaxPeerCriticCallsPerStep (2)!
		_, c3Body, err := callMCP(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"consult_peer_reviewer","arguments":{"question":"Third question over cap"}}}`)
		if err != nil || !strings.Contains(c3Body, `"isError":true`) || !strings.Contains(c3Body, "2/2") {
			return AdapterOutput{}, fmt.Errorf("expected 3rd call cap error, got: %s (%v)", c3Body, err)
		}

		if err := os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "deliverable.md"), []byte("# Final Verified\n"), 0o600); err != nil {
			return AdapterOutput{}, err
		}
		return AdapterOutput{SessionID: "main_ses_1", NumTurns: 3, FinalText: "Done"}, nil
	})

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:  filepath.Join(root, "data"),
		Adapters: []Adapter{mock},
		ResolveRoute: func(_ context.Context, _ string, role Role, _ string) (RoleRoute, error) {
			if role == RoleBlindReview {
				return RoleRoute{Engine: EngineMock, AppType: ccswitch.AppCodex, ProfileID: "rev", ModelOverride: "gpt-5.2-reviewer"}, nil
			}
			return RoleRoute{Engine: EngineMock, AppType: ccswitch.AppClaude, ProfileID: "exec", ModelOverride: "claude-sonnet-4-5"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	var peerEvents int
	res, err := rt.Run(ctx, TaskSpec{
		RunID:           "run_peer_cap_01",
		ProjectID:       "proj_1",
		Role:            RoleWorkflowExecute,
		Sandbox:         SandboxWorkspaceWrite,
		EnablePeerMCP:   true,
		ExpectedOutputs: []OutputContract{{RelPath: "out/deliverable.md", Required: true}},
	}, func(ev ExecEvent) {
		if ev.Kind == EventPeerCritic {
			peerEvents++
		}
	})
	if err != nil {
		t.Fatalf("rt.Run failed: %v", err)
	}
	if res.PeerMCPCalls != 2 || len(reviewerRuns) != 2 {
		t.Fatalf("expected exactly 2 peer MCP calls, got res=%d runs=%d", res.PeerMCPCalls, len(reviewerRuns))
	}
	if reviewerRuns[0].EnablePeerMCP || reviewerRuns[1].EnablePeerMCP {
		t.Fatal("reviewer spec MUST force EnablePeerMCP=false to prevent recursion")
	}
	if reviewerRuns[0].Sandbox != SandboxReadOnly || reviewerRuns[1].ResumeSessionID != "rev_ses_fixed_77" {
		t.Fatalf("unexpected reviewer specs: %+v", reviewerRuns)
	}
	if peerEvents < 4 {
		t.Fatalf("expected request+response EventPeerCritic telemetry events, got %d", peerEvents)
	}
}

func TestDirectHTTPAdapterReusesCCSwitchForSelectionEditVLMCriticAndImageGen(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()

	const claudeSecret = "anthropic-secret-key-direct-001"
	const openaiSecret = "openai-secret-key-direct-002"
	tinyPNG, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

	var sawVisionImageInOpenAI atomic.Bool
	var sawGeneratedImageAuth atomic.Bool

	claudeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != claudeSecret {
			http.Error(w, "missing real anthropic key", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet-4-5\",\"usage\":{\"input_tokens\":45,\"cache_read_input_tokens\":15,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Polished academic \"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"sentence.\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":12}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer claudeUpstream.Close()

	openaiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+openaiSecret {
			http.Error(w, "missing real openai key", http.StatusUnauthorized)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/v1/chat/completions":
			if bytes.Contains(rawBody, []byte("data:image/png;base64,")) {
				sawVisionImageInOpenAI.Store(true)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"model\":\"qwen-vl-max\",\"choices\":[{\"delta\":{\"content\":\"VLM Verdict: No label overlap; colorblind-safe Okabe-Ito palette verified.\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"model\":\"qwen-vl-max\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":310,\"completion_tokens\":22}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		case "/v1/images/generations":
			sawGeneratedImageAuth.Store(true)
			w.Header().Set("Content-Type", "application/json")
			b64 := base64.StdEncoding.EncodeToString(tinyPNG)
			fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, b64)
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer openaiUpstream.Close()

	ccMgr, err := ccswitch.Open(ccswitch.Config{
		BundledDBPath: filepath.Join(root, "cc-switch", "cc-switch.db"),
		HostHomeDir:   filepath.Join(root, "fake-home"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ccMgr.Close() })

	isCurr := true
	if _, err := ccMgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:        "claude-main",
		AppType:   ccswitch.AppClaude,
		Name:      "Claude Main",
		BaseURL:   claudeUpstream.URL,
		APIKey:    claudeSecret,
		Model:     "claude-sonnet-4-5",
		IsCurrent: &isCurr,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ccMgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:        "openai-multimodal",
		AppType:   ccswitch.AppCodex,
		Name:      "OpenAI Vision & Image",
		BaseURL:   openaiUpstream.URL + "/v1",
		APIKey:    openaiSecret,
		Model:     "qwen-vl-max",
		IsCurrent: &isCurr,
	}); err != nil {
		t.Fatal(err)
	}

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:  filepath.Join(root, "data"),
		CCSwitch: ccMgr,
		Adapters: []Adapter{NewDirectHTTPAdapter()},
		ResolveRoute: func(_ context.Context, _ string, role Role, _ string) (RoleRoute, error) {
			if role == RoleMultimodal {
				return RoleRoute{Engine: EngineDirectHTTP, AppType: ccswitch.AppCodex, ProfileID: "openai-multimodal", MaxTurns: 1}, nil
			}
			return RoleRoute{Engine: EngineDirectHTTP, AppType: ccswitch.AppClaude, ProfileID: "claude-main", MaxTurns: 1}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	// 1. 1-shot fast selection_edit reusing claude-main CC-Switch credentials.
	editRes, err := rt.Run(ctx, TaskSpec{
		RunID:      "run_direct_edit_01",
		ProjectID:  "proj_1",
		Role:       RoleSelectionEdit,
		Sandbox:    SandboxNoTools,
		UserPrompt: "Rewrite concisely.",
		ExpectedOutputs: []OutputContract{
			{RelPath: "out/deliverable.md", Required: true},
		},
	}, nil)
	if err != nil {
		t.Fatalf("DirectHTTP selection_edit failed: %v", err)
	}
	if editRes.FinalText != "Polished academic sentence." || editRes.CachedTokens != 15 {
		t.Fatalf("unexpected selection_edit result: %+v", editRes)
	}
	if string(editRes.Outputs["out/deliverable.md"].Content) != "Polished academic sentence." {
		t.Fatalf("expected harvested deliverable.md, got %q", string(editRes.Outputs["out/deliverable.md"].Content))
	}

	// 2. Five-step figure VLM Critic reusing openai-multimodal CC-Switch credentials (zero second key config).
	vlmRes, err := rt.Run(ctx, TaskSpec{
		RunID:      "run_direct_vlm_01",
		ProjectID:  "proj_1",
		Role:       RoleMultimodal,
		Sandbox:    SandboxNoTools,
		UserPrompt: "Inspect rendered figure PNG for label overlap and palette legibility.",
		Image: &ImageInput{
			Format: "png",
			Data:   tinyPNG,
		},
	}, nil)
	if err != nil {
		t.Fatalf("DirectHTTP VLM critic failed: %v", err)
	}
	if !sawVisionImageInOpenAI.Load() || !strings.Contains(vlmRes.FinalText, "Okabe-Ito") {
		t.Fatalf("unexpected VLM critic response: sawImage=%v text=%q", sawVisionImageInOpenAI.Load(), vlmRes.FinalText)
	}

	// 3. Async PNG image generation reusing the exact same CC-Switch profile.
	imgRes, err := rt.Run(ctx, TaskSpec{
		RunID:         "run_direct_img_01",
		ProjectID:     "proj_1",
		Role:          RoleMultimodal,
		Sandbox:       SandboxNoTools,
		ModelOverride: "gpt-image-1",
		ImageGen: &ImageGenSpec{
			Prompt:  "Clean schematic of higher-order simplicial complex",
			Size:    "1024x1024",
			Quality: "high",
		},
		ExpectedOutputs: []OutputContract{
			{RelPath: "out/figure.png", Required: true},
		},
	}, nil)
	if err != nil {
		t.Fatalf("DirectHTTP image generation failed: %v", err)
	}
	if !sawGeneratedImageAuth.Load() || !bytes.Equal(imgRes.GeneratedPNG, tinyPNG) || !bytes.Equal(imgRes.Outputs["out/figure.png"].Content, tinyPNG) {
		t.Fatalf("unexpected generated PNG bytes: len=%d", len(imgRes.GeneratedPNG))
	}
}

// TestBundledClaudeAndCodexCLIEndToEndWithPeerCriticAndWarmResumeRepair launches the REAL
// bundled `runtime/node + runtime/claude-cli/cli.js` (v2.0.76) AND REAL bundled
// `runtime/codex-cli/.../codex.exe` (v0.46.0) against deterministic local httptest gateways!
// It verifies:
//   - E1: claude-cli calls `consult_peer_reviewer` mid-step over Streamable HTTP MCP ->
//     host dispatches real heterogeneous `codex-cli` (`--sandbox read-only`) ->
//     gate catches `@fake2099` -> `claude-cli --resume <session_id>` repairs `out/deliverable.md` in place!
//   - E2: standalone `codex-cli` blind review + warm `codex exec ... resume <thread_id>` gate repair!
func TestBundledClaudeAndCodexCLIEndToEndWithPeerCriticAndWarmResumeRepair(t *testing.T) {
	ctx := t.Context()
	repoRuntimeDir, err := filepath.Abs(filepath.Join("..", "..", "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(repoRuntimeDir, ManifestFilename)); errors.Is(statErr, os.ErrNotExist) {
		t.Skip("bundled runtime/manifest.json not present; skipping real CLI binary integration test")
	}

	root := t.TempDir()
	const realAnthropicKey = "test-real-anthropic-upstream-key"
	const realOpenAIKey = "test-real-openai-upstream-key"

	var (
		anthropicAgentTurns atomic.Int32
		sawPeerMCPToolDef   atomic.Bool
		sawResumeHistory    atomic.Bool
		codexRequests       atomic.Int32
	)

	// Deterministic local Anthropic Messages SSE server driving real bundled claude-cli v2.0.76.
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":64}`))
			return
		}
		if r.Header.Get("x-api-key") != realAnthropicKey {
			http.Error(w, "unauthorized anthropic request", http.StatusUnauthorized)
			return
		}
		rawReq, _ := io.ReadAll(r.Body)
		var parsed struct {
			Model    string            `json:"model"`
			Stream   bool              `json:"stream"`
			Messages []json.RawMessage `json:"messages"`
			Tools    []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(rawReq, &parsed)

		// Auxiliary background probes without agent tools (e.g. quota/topic helper) get a fast minimal reply.
		hasWriteOrPeerTool := false
		for _, tool := range parsed.Tools {
			if tool.Name == "mcp__peer_critic__consult_peer_reviewer" {
				sawPeerMCPToolDef.Store(true)
				hasWriteOrPeerTool = true
			}
			if tool.Name == "Write" || tool.Name == "Edit" {
				hasWriteOrPeerTool = true
			}
		}
		if !hasWriteOrPeerTool {
			writeAnthropicTextReply(w, parsed.Model, parsed.Stream, "ok")
			return
		}

		reqStr := string(rawReq)
		turn := anthropicAgentTurns.Add(1)
		switch turn {
		case 1:
			// Turn 1: Consult heterogeneous peer reviewer via Streamable HTTP MCP!
			writeAnthropicToolUseSSE(w, parsed.Model, "toolu_peer_01", "mcp__peer_critic__consult_peer_reviewer",
				`{"question":"Verify finite-size scaling exponent for Kuramoto order parameter"}`)
		case 2:
			// Turn 2: Receive Codex peer review result and write initial draft containing intentional gate defect [@fake2099].
			draft := "# Kuramoto Synchronization\nFinite-size fluctuation scales as O(N^{-1/2}) per peer review.\n Hallucinated ref: [@fake2099]\n"
			argsBytes, _ := json.Marshal(map[string]string{
				"file_path": "out/deliverable.md",
				"content":   draft,
			})
			writeAnthropicToolUseSSE(w, parsed.Model, "toolu_write_01", "Write", string(argsBytes))
		case 3:
			// Turn 3: Complete initial run.
			writeAnthropicTextReply(w, parsed.Model, parsed.Stream, "Initial draft written to out/deliverable.md.")
		case 4:
			// Turn 4 (Warm --resume repair turn 1): Verify resumed transcript + gate defect arrived, then overwrite fixed file!
			if strings.Contains(reqStr, "toolu_write_01") && strings.Contains(reqStr, "@fake2099") {
				sawResumeHistory.Store(true)
			}
			repaired := "# Kuramoto Synchronization\nFinite-size fluctuation scales as O(N^{-1/2}) per peer review.\n Verified ref: [@kuramoto1975]\n"
			argsBytes, _ := json.Marshal(map[string]string{
				"file_path": "out/deliverable.md",
				"content":   repaired,
			})
			writeAnthropicToolUseSSE(w, parsed.Model, "toolu_write_02", "Write", string(argsBytes))
		default:
			// Turn 5 (Warm --resume repair completion).
			writeAnthropicTextReply(w, parsed.Model, parsed.Stream, "Repaired deliverable citation key.")
		}
	}))
	defer anthropicSrv.Close()

	// Deterministic local OpenAI Responses SSE server driving real bundled codex-cli v0.46.0.
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+realOpenAIKey {
			http.Error(w, "unauthorized openai request", http.StatusUnauthorized)
			return
		}
		rawReq, _ := io.ReadAll(r.Body)
		callNo := codexRequests.Add(1)
		reqText := string(rawReq)

		reply := "Peer Critique: Explicitly state O(N^{-1/2}) finite-size scaling above critical coupling K_c."
		if strings.Contains(reqText, "STANDALONE_BLIND_REVIEW") {
			if strings.Contains(reqText, "MISSING_VERDICT_TAG") {
				// Warm resume repair call on codex-cli!
				reply = "## Blind Review Report\n- Rigor: 8.5/10\n[VERDICT: MINOR_REVISION]\n"
			} else {
				// First attempt omits [VERDICT: ...] to trigger codex exec resume warm repair!
				reply = "## Blind Review Report\n- Rigor: 8.5/10\n"
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		respID := fmt.Sprintf("resp_codex_%d", callNo)
		msgID := fmt.Sprintf("msg_codex_%d", callNo)
		createdJSON, _ := json.Marshal(map[string]any{
			"type":     "response.created",
			"response": map[string]any{"id": respID},
		})
		itemDoneJSON, _ := json.Marshal(map[string]any{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item": map[string]any{
				"type":   "message",
				"id":     msgID,
				"status": "completed",
				"role":   "assistant",
				"content": []map[string]any{
					{"type": "output_text", "text": reply},
				},
			},
		})
		completedJSON, _ := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id": respID,
				"usage": map[string]any{
					"input_tokens":          90,
					"input_tokens_details":  map[string]any{"cached_tokens": 30},
					"output_tokens":         28,
					"output_tokens_details": map[string]any{"reasoning_tokens": 0},
					"total_tokens":          118,
				},
			},
		})
		fmt.Fprintf(w, "event: response.created\ndata: %s\n\n", createdJSON)
		fmt.Fprintf(w, "event: response.output_item.done\ndata: %s\n\n", itemDoneJSON)
		fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", completedJSON)
	}))
	defer openaiSrv.Close()

	ccMgr, err := ccswitch.Open(ccswitch.Config{
		BundledDBPath: filepath.Join(root, "cc-switch", "cc-switch.db"),
		HostHomeDir:   filepath.Join(root, "fake-home"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ccMgr.Close() })

	isCurr := true
	if _, err := ccMgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:        "claude-e1",
		AppType:   ccswitch.AppClaude,
		Name:      "Claude E1 Gateway",
		BaseURL:   anthropicSrv.URL,
		APIKey:    realAnthropicKey,
		Model:     "claude-sonnet-4-5",
		IsCurrent: &isCurr,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ccMgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:        "codex-e2",
		AppType:   ccswitch.AppCodex,
		Name:      "Codex E2 Gateway",
		BaseURL:   openaiSrv.URL,
		APIKey:    realOpenAIKey,
		Model:     "gpt-5.2",
		WireAPI:   "responses",
		IsCurrent: &isCurr,
	}); err != nil {
		t.Fatal(err)
	}

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:      filepath.Join(root, "data"),
		RuntimeDir:   repoRuntimeDir,
		AllowHostCLI: false,
		CCSwitch:     ccMgr,
		Adapters: []Adapter{
			NewClaudeCLIAdapter(),
			NewCodexCLIAdapter(),
			NewDirectHTTPAdapter(),
		},
		ResolveRoute: func(_ context.Context, _ string, role Role, _ string) (RoleRoute, error) {
			if role == RoleBlindReview {
				return RoleRoute{
					Engine:         EngineCodexCLI,
					AppType:        ccswitch.AppCodex,
					ProfileID:      "codex-e2",
					MaxTurns:       6,
					AllowWebSearch: false,
				}, nil
			}
			return RoleRoute{
				Engine:         EngineClaudeCLI,
				AppType:        ccswitch.AppClaude,
				ProfileID:      "claude-e1",
				MaxTurns:       8,
				AllowWebSearch: false,
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	// Part A (E1): Real bundled claude-cli + mid-step Peer-Critic MCP (routing to real bundled codex-cli!) + warm --resume gate repair!
	e1Res, err := rt.Run(ctx, TaskSpec{
		RunID:          "run_real_e1_claude",
		ProjectID:      "proj_e1",
		Role:           RoleWorkflowExecute,
		Sandbox:        SandboxWorkspaceWrite,
		EnablePeerMCP:  true,
		AllowWebSearch: false,
		WallTimeout:    2 * time.Minute,
		SystemContract: "Write final deliverable to out/deliverable.md using only verified citation keys.",
		UserPrompt:     "Derive finite-size Kuramoto synchronization scaling and consult peer reviewer before writing.",
		ExpectedOutputs: []OutputContract{
			{RelPath: "out/deliverable.md", Required: true},
		},
		GateValidator: func(_ context.Context, _ *Sandbox, outputs map[string]HarvestedFile) ([]string, error) {
			text := string(outputs["out/deliverable.md"].Content)
			if strings.Contains(text, "@fake2099") {
				return []string{"Line 3 cites unverified key @fake2099; replace with verified @kuramoto1975"}, nil
			}
			return nil, nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("E1 real bundled claude-cli + peer-critic + warm resume failed: %v", err)
	}
	if !sawPeerMCPToolDef.Load() {
		t.Fatal("expected real claude-cli to register mcp__peer_critic__consult_peer_reviewer from Streamable HTTP MCP server")
	}
	if e1Res.PeerMCPCalls != 1 {
		t.Fatalf("expected PeerMCPCalls=1, got %d", e1Res.PeerMCPCalls)
	}
	if e1Res.RepairAttempts != 1 || !sawResumeHistory.Load() {
		t.Fatalf("expected 1 warm --resume repair preserving transcript history, got repairs=%d sawHistory=%v", e1Res.RepairAttempts, sawResumeHistory.Load())
	}
	finalDraft := string(e1Res.Outputs["out/deliverable.md"].Content)
	if strings.Contains(finalDraft, "@fake2099") || !strings.Contains(finalDraft, "@kuramoto1975") {
		t.Fatalf("expected repaired deliverable without @fake2099, got:\n%s", finalDraft)
	}

	// Part B (E2): Real bundled codex-cli standalone blind review (`--sandbox read-only`) + warm `codex exec ... resume` gate repair!
	e2Res, err := rt.Run(ctx, TaskSpec{
		RunID:          "run_real_e2_codex",
		ProjectID:      "proj_e2",
		Role:           RoleBlindReview,
		Sandbox:        SandboxReadOnly,
		ForbidModelID:  "claude-sonnet-4-5",
		AllowWebSearch: false,
		WallTimeout:    2 * time.Minute,
		SystemContract: "Include [VERDICT: ...] tag at the end of your blind review.",
		UserPrompt:     "STANDALONE_BLIND_REVIEW: Review workspace/manuscript.md rigorously.",
		WorkspaceFiles: []VersionedFile{
			{Path: "manuscript.md", Content: []byte("# Manuscript\nVerified [@kuramoto1975].\n")},
		},
		ExpectedOutputs: []OutputContract{
			{RelPath: "out/deliverable.md", Required: true},
		},
		GateValidator: func(_ context.Context, _ *Sandbox, outputs map[string]HarvestedFile) ([]string, error) {
			text := string(outputs["out/deliverable.md"].Content)
			if !strings.Contains(text, "[VERDICT:") {
				return []string{"MISSING_VERDICT_TAG: append explicit [VERDICT: MINOR_REVISION] tag"}, nil
			}
			return nil, nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("E2 real bundled codex-cli blind review + resume repair failed: %v", err)
	}
	if e2Res.Engine != EngineCodexCLI || e2Res.AdversarialStatus != AdversarialHeterogeneousVerified {
		t.Fatalf("unexpected E2 result metadata: %+v", e2Res)
	}
	if e2Res.RepairAttempts != 1 {
		t.Fatalf("expected 1 warm resume repair on codex-cli, got %d", e2Res.RepairAttempts)
	}
	reviewText := string(e2Res.Outputs["out/deliverable.md"].Content)
	if !strings.Contains(reviewText, "[VERDICT: MINOR_REVISION]") {
		t.Fatalf("expected repaired blind review verdict, got:\n%s", reviewText)
	}
}

func writeAnthropicTextReply(w http.ResponseWriter, model string, stream bool, text string) {
	if model == "" {
		model = "claude-sonnet-4-5"
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		resp, _ := json.Marshal(map[string]any{
			"id":          "msg_sync_01",
			"type":        "message",
			"role":        "assistant",
			"model":       model,
			"stop_reason": "end_turn",
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
			"usage": map[string]any{
				"input_tokens":  32,
				"output_tokens": 12,
			},
		})
		_, _ = w.Write(resp)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	startEv, _ := json.Marshal(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            "msg_stream_01",
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":                80,
				"cache_creation_input_tokens": 0,
				"cache_read_input_tokens":     20,
				"output_tokens":               1,
			},
		},
	})
	deltaEv, _ := json.Marshal(map[string]any{
		"type":  "content_block_delta",
		"index": 0,
		"delta": map[string]any{"type": "text_delta", "text": text},
	})
	fmt.Fprintf(w, "event: message_start\ndata: %s\n\n", startEv)
	fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", deltaEv)
	fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":16}}\n\n")
	fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

func writeAnthropicToolUseSSE(w http.ResponseWriter, model, toolID, toolName, inputJSON string) {
	if model == "" {
		model = "claude-sonnet-4-5"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	startEv, _ := json.Marshal(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            "msg_tool_" + toolID,
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":                110,
				"cache_creation_input_tokens": 10,
				"cache_read_input_tokens":     30,
				"output_tokens":               1,
			},
		},
	})
	blockStartEv, _ := json.Marshal(map[string]any{
		"type":  "content_block_start",
		"index": 0,
		"content_block": map[string]any{
			"type":  "tool_use",
			"id":    toolID,
			"name":  toolName,
			"input": map[string]any{},
		},
	})
	deltaEv, _ := json.Marshal(map[string]any{
		"type":  "content_block_delta",
		"index": 0,
		"delta": map[string]any{
			"type":         "input_json_delta",
			"partial_json": inputJSON,
		},
	})
	fmt.Fprintf(w, "event: message_start\ndata: %s\n\n", startEv)
	fmt.Fprintf(w, "event: content_block_start\ndata: %s\n\n", blockStartEv)
	fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", deltaEv)
	fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":38}}\n\n")
	fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}
