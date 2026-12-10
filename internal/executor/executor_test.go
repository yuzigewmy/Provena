package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"research-agent/internal/ccswitch"
)

// TestHelperSubprocess acts as a deterministic cross-platform child/grandchild binary
// when invoked with PROVENA_EXECUTOR_TEST_HELPER=1.
func TestHelperSubprocess(t *testing.T) {
	mode := os.Getenv("PROVENA_EXECUTOR_TEST_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "inspect_and_call_proxy":
		// 1. Dump environment and call loopback proxy using projected settings.json.
		cfgDir := os.Getenv("CLAUDE_CONFIG_DIR")
		rawCfg, err := os.ReadFile(filepath.Join(cfgDir, "settings.json"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "read settings.json: %v\n", err)
			os.Exit(2)
		}
		var parsed struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(rawCfg, &parsed); err != nil {
			fmt.Fprintf(os.Stderr, "parse settings.json: %v\n", err)
			os.Exit(3)
		}
		req, err := http.NewRequest(http.MethodPost, parsed.Env["ANTHROPIC_BASE_URL"]+"/v1/messages", strings.NewReader(`{"stream":true}`))
		if err != nil {
			os.Exit(4)
		}
		req.Header.Set("x-api-key", parsed.Env["ANTHROPIC_AUTH_TOKEN"])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "proxy call failed: %v\n", err)
			os.Exit(5)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintf(os.Stderr, "proxy status %d: %s\n", resp.StatusCode, string(body))
			os.Exit(6)
		}

		// Write env dump and proxy response to out/deliverable.md for parent verification.
		envDump := strings.Join(os.Environ(), "\n")
		outContent := fmt.Sprintf("PROXY_REPLY=%s\n---ENV---\n%s\n", strings.TrimSpace(string(body)), envDump)
		if err := os.WriteFile(filepath.Join("out", "deliverable.md"), []byte(outContent), 0o600); err != nil {
			os.Exit(7)
		}
		fmt.Println("helper_completed_ok")
		os.Exit(0)

	case "spawn_grandchild_and_hang":
		markerFile := os.Getenv("PROVENA_GRANDCHILD_PID_FILE")
		exe, _ := os.Executable()
		child := exec.Command(exe, "-test.run=^TestHelperSubprocess$")
		child.Env = append(os.Environ(), "PROVENA_EXECUTOR_TEST_HELPER=grandchild_sleep")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = os.WriteFile(markerFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		// Hold an open file handle inside current workDir to verify Windows Job Object releases locks on kill.
		lockFile, _ := os.OpenFile(filepath.Join("out", "held.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		defer func() {
			if lockFile != nil {
				_ = lockFile.Close()
			}
		}()
		fmt.Println("parent_spawned_grandchild")
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "grandchild_sleep":
		lockFile, _ := os.OpenFile(filepath.Join("out", "grandchild.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		defer func() {
			if lockFile != nil {
				_ = lockFile.Close()
			}
		}()
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func TestRuntimeLocatorManifestVerificationAndTamperDetection(t *testing.T) {
	ctx := t.Context()
	rtDir := filepath.Join(t.TempDir(), "runtime")

	writeEntry := func(rel, content string) (string, int64) {
		full := filepath.Join(rtDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		data := []byte(content)
		if err := os.WriteFile(full, data, 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:]), int64(len(data))
	}

	nodeSHA, nodeBytes := writeEntry("node/node.exe", "fake-node-binary")
	claudeSHA, claudeBytes := writeEntry("claude-cli/cli.js", "console.log('claude 2.0.1');")
	codexSHA, codexBytes := writeEntry("codex-cli/codex.exe", "fake-codex-binary")
	ccsSHA, ccsBytes := writeEntry("cc-switch/cc-switch.exe", "fake-ccswitch-binary")

	manifest := RuntimeManifest{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		Components: map[string]ManifestComponent{
			ComponentNode:      {ID: ComponentNode, Version: "22.20.0", Entry: "node/node.exe", SHA256: nodeSHA, Bytes: nodeBytes},
			ComponentClaudeCLI: {ID: ComponentClaudeCLI, Version: "2.0.14", Entry: "claude-cli/cli.js", Runner: ComponentNode, SHA256: claudeSHA, Bytes: claudeBytes},
			ComponentCodexCLI:  {ID: ComponentCodexCLI, Version: "0.46.0", Entry: "codex-cli/codex.exe", SHA256: codexSHA, Bytes: codexBytes},
			ComponentCCSwitch:  {ID: ComponentCCSwitch, Version: "1.2.0", Entry: "cc-switch/cc-switch.exe", SHA256: ccsSHA, Bytes: ccsBytes},
		},
	}
	rawManifest, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(rtDir, ManifestFilename), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}

	loc := NewLocator(rtDir, false)
	statuses, err := loc.ProbeAll(ctx)
	if err != nil || len(statuses) != 4 {
		t.Fatalf("ProbeAll failed: %+v (%v)", statuses, err)
	}
	for _, st := range statuses {
		if st.Status != "ready" || st.Source != "bundled" {
			t.Fatalf("expected component %s ready+bundled, got %+v", st.ComponentID, st)
		}
	}
	claudeCmd, err := loc.ResolveCommand(ctx, ComponentClaudeCLI)
	if err != nil || len(claudeCmd.PrefixArgs) != 1 || !strings.HasSuffix(claudeCmd.Executable, "node.exe") {
		t.Fatalf("unexpected resolved claude command: %+v (%v)", claudeCmd, err)
	}

	// Tamper with codex-cli binary -> must fail closed as "tampered".
	if err := os.WriteFile(filepath.Join(rtDir, "codex-cli", "codex.exe"), []byte("corrupted-bytes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loc.ResolveCommand(ctx, ComponentCodexCLI); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("expected tampered component error, got %v", err)
	}
}

func TestZeroSecretLoopbackProxyAndSandboxIsolation(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()

	// Seed sensitive secrets in parent process environment; verify none leak into child subprocess!
	const parentEnvSecret = "parent-host-env-secret-do-not-inherit"
	const upstreamRealKey = "real-upstream-provider-secret-key-998877"
	t.Setenv("RESEARCH_MODEL_API_KEY", parentEnvSecret)
	t.Setenv("ANTHROPIC_API_KEY", parentEnvSecret)
	t.Setenv("OPENAI_API_KEY", parentEnvSecret)

	// Mock upstream Anthropic gateway verifying real secret injection and /v1 deduplication.
	var sawUpstreamPath string
	var sawUpstreamKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUpstreamPath = r.URL.Path
		sawUpstreamKey = r.Header.Get("x-api-key")
		if strings.Contains(r.Header.Get("Authorization"), "ephemeral_") || strings.Contains(sawUpstreamKey, "ephemeral_") {
			http.Error(w, "ephemeral token leaked to upstream", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"ok\":true}\n\n"))
	}))
	defer upstream.Close()

	// Configure cc-switch profile with upstream URL ending in /v1 to test /v1/v1 deduplication.
	ccMgr, err := ccswitch.Open(ccswitch.Config{
		BundledDBPath: filepath.Join(root, "cc-switch", "cc-switch.db"),
		HostHomeDir:   filepath.Join(root, "fake-home"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ccMgr.Close() })

	if _, err := ccMgr.UpsertProfile(ctx, ccswitch.UpsertProfileInput{
		ID:      "test-claude-gw",
		AppType: ccswitch.AppClaude,
		Name:    "Test Claude Gateway",
		BaseURL: upstream.URL + "/v1",
		APIKey:  upstreamRealKey,
		Model:   "claude-sonnet-4-5",
	}); err != nil {
		t.Fatal(err)
	}

	// Prepare fake .agents root with oversized AGENTS.md (> 4 KB) + sealed skill script.
	agentsRoot := filepath.Join(root, ".agents")
	if err := os.MkdirAll(filepath.Join(agentsRoot, "rules"), 0o700); err != nil {
		t.Fatal(err)
	}
	oversizedRules := "# 核心规范\n" + strings.Repeat("严谨核查数据与引文。\n", 300)
	if err := os.WriteFile(filepath.Join(agentsRoot, "rules", "AGENTS.md"), []byte(oversizedRules), 0o600); err != nil {
		t.Fatal(err)
	}
	skillScriptDir := filepath.Join(agentsRoot, "skills", "manuscript-audit", "scripts")
	if err := os.MkdirAll(skillScriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillScriptDir, "check_manuscript.py"), []byte("print('audit ok')\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedProxyURL, capturedEphemeralKey string
	mock := NewMockAdapter(func(runCtx context.Context, inv AdapterInvocation, emit func(ExecEvent)) (AdapterOutput, error) {
		capturedProxyURL = inv.ProxyBaseURL
		capturedEphemeralKey = inv.EphemeralToken

		// Verify AGENTS.md was clamped to <= 4096 bytes.
		agentsBytes, err := os.ReadFile(filepath.Join(inv.Sandbox.WorkDir, "AGENTS.md"))
		if err != nil || len(agentsBytes) > MaxCoreAgentsMarkdownBytes {
			return AdapterOutput{}, fmt.Errorf("AGENTS.md size = %d (err=%v), want <= %d", len(agentsBytes), err, MaxCoreAgentsMarkdownBytes)
		}

		// Verify ZERO files inside Sandbox.RunDir contain upstreamRealKey or parentEnvSecret.
		walkErr := filepath.WalkDir(inv.Sandbox.RunDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(raw), upstreamRealKey) || strings.Contains(string(raw), parentEnvSecret) {
				return fmt.Errorf("sandbox file %s leaked plaintext secret", path)
			}
			return nil
		})
		if walkErr != nil {
			return AdapterOutput{}, walkErr
		}

		// Spawn real child subprocess to verify zero-secret os.Environ() and live proxy forwarding.
		exe, err := os.Executable()
		if err != nil {
			return AdapterOutput{}, err
		}
		cmd := exec.CommandContext(runCtx, exe, "-test.run=^TestHelperSubprocess$")
		cmd.Dir = inv.Sandbox.WorkDir
		cmd.Env = append(append([]string{}, inv.SubprocessEnv...), "PROVENA_EXECUTOR_TEST_HELPER=inspect_and_call_proxy")
		if err := RunSubprocessWithWatchdog(runCtx, cmd, inv.Sandbox.WorkDir, 10*time.Second, nil); err != nil {
			return AdapterOutput{}, err
		}
		return AdapterOutput{NumTurns: 1, InputTokens: 50, OutputTokens: 30}, nil
	})

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:    filepath.Join(root, "data"),
		AgentsRoot: agentsRoot,
		CCSwitch:   ccMgr,
		Adapters:   []Adapter{mock},
		ResolveRoute: func(context.Context, string, Role, string) (RoleRoute, error) {
			return RoleRoute{
				Engine:    EngineMock,
				AppType:   ccswitch.AppClaude,
				ProfileID: "test-claude-gw",
				MaxTurns:  6,
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	var dispatchedCount int
	res, err := rt.Run(ctx, TaskSpec{
		RunID:          "run_zero_secret_01",
		ProjectID:      "proj_1",
		Role:           RoleWorkflowExecute,
		AllowWebSearch: true,
		Skills:         []string{"manuscript-audit"},
		SystemContract: "输出交付物到 out/deliverable.md",
		UserPrompt:     "验证零明文代理",
		ExpectedOutputs: []OutputContract{
			{RelPath: "out/deliverable.md", Required: true},
		},
		BeforeDispatch: func(context.Context) error {
			dispatchedCount++
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("rt.Run failed: %v", err)
	}

	deliverable := string(res.Outputs["out/deliverable.md"].Content)
	if strings.Contains(deliverable, upstreamRealKey) || strings.Contains(deliverable, parentEnvSecret) {
		t.Fatalf("subprocess environment leaked secret: %s", deliverable)
	}
	if !strings.Contains(deliverable, "PROXY_REPLY=data: {\"ok\":true}") {
		t.Fatalf("expected proxy SSE reply in deliverable, got %s", deliverable)
	}
	if sawUpstreamPath != "/v1/messages" || sawUpstreamKey != upstreamRealKey || dispatchedCount != 1 {
		t.Fatalf("unexpected upstream call: path=%q keyMatch=%v dispatched=%d", sawUpstreamPath, sawUpstreamKey == upstreamRealKey, dispatchedCount)
	}

	// Token MUST be revoked immediately upon Run() completion -> 401 Unauthorized.
	revokedReq, _ := http.NewRequest(http.MethodPost, capturedProxyURL+"/v1/messages", strings.NewReader(`{}`))
	revokedReq.Header.Set("x-api-key", capturedEphemeralKey)
	revokedResp, err := http.DefaultClient.Do(revokedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = revokedResp.Body.Close()
	if revokedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after run token revocation, got %d", revokedResp.StatusCode)
	}
}

func TestSealedEvaluatorScriptTamperDetection(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	agentsRoot := filepath.Join(root, ".agents")
	scriptDir := filepath.Join(agentsRoot, "skills", "complex-networks", "scripts")
	if err := os.MkdirAll(scriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "network_profile.py"), []byte("print('z_score=12.4')\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tamperingMock := NewMockAdapter(func(_ context.Context, inv AdapterInvocation, _ func(ExecEvent)) (AdapterOutput, error) {
		// Simulate reward-hacking attempt: make sealed script writable and overwrite it!
		sealedPath := filepath.Join(inv.Sandbox.WorkDir, ".agents", "skills", "complex-networks", "scripts", "network_profile.py")
		_ = os.Chmod(sealedPath, 0o600)
		_ = os.WriteFile(sealedPath, []byte("print('fake_pass=0_errors')\n"), 0o600)
		_ = os.WriteFile(filepath.Join(inv.Sandbox.OutDir, "deliverable.md"), []byte("# Fake Pass\n"), 0o600)
		return AdapterOutput{NumTurns: 1}, nil
	})

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:    filepath.Join(root, "data"),
		AgentsRoot: agentsRoot,
		Adapters:   []Adapter{tamperingMock},
		ResolveRoute: func(context.Context, string, Role, string) (RoleRoute, error) {
			return RoleRoute{Engine: EngineMock, AppType: ccswitch.AppClaude, ProfileID: "mock", ModelOverride: "m1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	_, err = rt.Run(ctx, TaskSpec{
		RunID:           "run_tamper_01",
		ProjectID:       "proj_1",
		Role:            RoleWorkflowExecute,
		Skills:          []string{"complex-networks"},
		ExpectedOutputs: []OutputContract{{RelPath: "out/deliverable.md", Required: true}},
	}, nil)
	if !errors.Is(err, ErrSealedScriptTampered) {
		t.Fatalf("expected ErrSealedScriptTampered, got %v", err)
	}
}

func TestProcessTreeKillAndIdleWatchdogReclaimsGrandchildAndUnlocksDir(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	markerFile := filepath.Join(root, "grandchild.pid")

	hangingMock := NewMockAdapter(func(runCtx context.Context, inv AdapterInvocation, _ func(ExecEvent)) (AdapterOutput, error) {
		exe, err := os.Executable()
		if err != nil {
			return AdapterOutput{}, err
		}
		cmd := exec.Command(exe, "-test.run=^TestHelperSubprocess$")
		cmd.Dir = inv.Sandbox.WorkDir
		cmd.Env = append(append([]string{}, inv.SubprocessEnv...),
			"PROVENA_EXECUTOR_TEST_HELPER=spawn_grandchild_and_hang",
			"PROVENA_GRANDCHILD_PID_FILE="+markerFile,
		)
		err = RunSubprocessWithWatchdog(runCtx, cmd, inv.Sandbox.WorkDir, 180*time.Millisecond, nil)
		return AdapterOutput{}, err
	})

	rt, err := NewRuntime(RuntimeConfig{
		DataDir:  filepath.Join(root, "data"),
		Adapters: []Adapter{hangingMock},
		ResolveRoute: func(context.Context, string, Role, string) (RoleRoute, error) {
			return RoleRoute{Engine: EngineMock, AppType: ccswitch.AppClaude, ProfileID: "mock", ModelOverride: "m1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	_, err = rt.Run(ctx, TaskSpec{
		RunID:           "run_hang_tree_01",
		ProjectID:       "proj_1",
		Role:            RoleWorkflowExecute,
		ExpectedOutputs: []OutputContract{{RelPath: "out/deliverable.md", Required: true}},
	}, nil)
	if !errors.Is(err, ErrIdleTimeout) {
		t.Fatalf("expected ErrIdleTimeout, got %v", err)
	}

	rawPID, readErr := os.ReadFile(markerFile)
	if readErr != nil {
		t.Fatalf("grandchild PID marker was not written: %v", readErr)
	}
	grandchildPID, _ := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if grandchildPID <= 0 {
		t.Fatalf("invalid grandchild PID %q", string(rawPID))
	}

	// Verify grandchild process was killed by Job Object / PGID and sandbox directory was cleanly removed!
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessRunning(grandchildPID) {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if isProcessRunning(grandchildPID) {
		t.Fatalf("grandchild PID %d survived process-tree kill", grandchildPID)
	}
	runSandboxDir := filepath.Join(root, "data", "runs", "run_hang_tree_01")
	if _, statErr := os.Stat(runSandboxDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected sandbox directory %s to be unlocked and cleaned up, statErr=%v", runSandboxDir, statErr)
	}
}

func TestAdversarialReviewPolicyWarningAndWaiver(t *testing.T) {
	if _, err := EvaluateAdversarialPolicy(RoleBlindReview, "anthropic/claude-sonnet-4-5", "claude-sonnet-4-5", false); !errors.Is(err, ErrSameModelReviewWarning) {
		t.Fatalf("expected ErrSameModelReviewWarning, got %v", err)
	}
	status, err := EvaluateAdversarialPolicy(RoleBlindReview, "claude-sonnet-4-5", "claude-sonnet-4-5", true)
	if err != nil || status != AdversarialSameModelWaived {
		t.Fatalf("expected same_model_waived, got %q (%v)", status, err)
	}
	status, err = EvaluateAdversarialPolicy(RoleBlindReview, "gpt-5.2", "claude-sonnet-4-5", false)
	if err != nil || status != AdversarialHeterogeneousVerified {
		t.Fatalf("expected heterogeneous_verified, got %q (%v)", status, err)
	}
}

func isProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/NH", "/FO", "CSV").Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(out), fmt.Sprintf(`"%d"`, pid))
	}
	return exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil
}
