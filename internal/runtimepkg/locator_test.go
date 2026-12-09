package runtimepkg

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBundledManifestVerificationAndTamperDetection(t *testing.T) {
	rtDir := t.TempDir()
	codexName := "codex"
	if runtime.GOOS == "windows" {
		codexName = "codex.exe"
	}
	codexRel := filepath.Join("codex-cli", codexName)
	codexAbs := filepath.Join(rtDir, codexRel)
	if err := os.MkdirAll(filepath.Dir(codexAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho 'codex-cli 0.174.0'\n"
	if err := os.WriteFile(codexAbs, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	digest, size, ok, err := VerifyFileSHA256(codexAbs, "")
	if err != nil || !ok || digest == "" || size == 0 {
		t.Fatalf("VerifyFileSHA256 failed: digest=%q size=%d ok=%v err=%v", digest, size, ok, err)
	}
	if err := WriteManifest(rtDir, Manifest{
		SchemaVersion: 1,
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		GeneratedAt:   "2026-12-09T00:00:00Z",
		Components: map[string]ComponentEntry{
			ComponentCodexCLI: {
				ID:      ComponentCodexCLI,
				Version: "0.174.0",
				RelPath: filepath.ToSlash(codexRel),
				SHA256:  digest,
				Size:    size,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv(EnvCodexBin, "")
	loc := NewLocator(rtDir)
	status := loc.ResolveCodexCLI()
	if !status.Ready || !status.ChecksumOK || status.Source != "bundled" {
		t.Fatalf("expected ready bundled codex-cli, got %+v", status)
	}

	// Tamper with the bundled binary and verify manifest check rejects it.
	if err := os.WriteFile(codexAbs, []byte(script+"# tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tampered := loc.ResolveCodexCLI()
	if tampered.Ready || tampered.ChecksumOK {
		t.Fatalf("expected tampered bundled codex-cli to be rejected, got %+v", tampered)
	}
	if !strings.Contains(tampered.Message, "SHA-256") {
		t.Fatalf("expected SHA-256 error message, got %q", tampered.Message)
	}
}

func TestBundledClaudeCLIUsesBundledNode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}
	rtDir := t.TempDir()
	nodeAbs := filepath.Join(rtDir, "node", "bin", "node")
	cliAbs := filepath.Join(rtDir, "claude-cli", "cli.js")
	if err := os.MkdirAll(filepath.Dir(nodeAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cliAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nodeAbs, []byte("#!/bin/sh\necho '2.0.99 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliAbs, []byte("// claude cli entry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nodeSum, nodeSize, _, _ := VerifyFileSHA256(nodeAbs, "")
	cliSum, cliSize, _, _ := VerifyFileSHA256(cliAbs, "")
	if err := WriteManifest(rtDir, Manifest{
		SchemaVersion: 1,
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		GeneratedAt:   "2026-12-09T00:00:00Z",
		Components: map[string]ComponentEntry{
			ComponentNode:      {ID: ComponentNode, Version: "24.20.0", RelPath: "node/bin/node", SHA256: nodeSum, Size: nodeSize},
			ComponentClaudeCLI: {ID: ComponentClaudeCLI, Version: "2.0.99", RelPath: "claude-cli/cli.js", SHA256: cliSum, Size: cliSize},
		},
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvNodeBin, "")
	t.Setenv(EnvClaudeBin, "")
	loc := NewLocator(rtDir)
	claude := loc.ResolveClaudeCLI()
	if !claude.Ready || claude.Source != "bundled" || claude.Command != nodeAbs || len(claude.ArgsPrefix) != 1 || claude.ArgsPrefix[0] != cliAbs {
		t.Fatalf("unexpected bundled claude resolution: %+v", claude)
	}
	report := loc.InspectAll(context.Background())
	if !report.Bundled || !report.ManifestValid || len(report.Components) != 4 {
		t.Fatalf("unexpected report: %+v", report)
	}
	// Builtin CC-Switch control plane must always report ready.
	var ccFound bool
	for _, c := range report.Components {
		if c.ID == ComponentCCSwitch && c.Ready {
			ccFound = true
		}
	}
	if !ccFound {
		t.Fatalf("expected ready cc-switch component in report: %+v", report.Components)
	}
}

func TestLocatorIsolatesFromHostPathByDefault(t *testing.T) {
	emptyRuntime := filepath.Join(t.TempDir(), ".provena", "runtime")
	t.Setenv(EnvNodeBin, "")
	t.Setenv(EnvClaudeBin, "")
	t.Setenv(EnvCodexBin, "")
	t.Setenv(EnvCCSwitchBin, "")
	t.Setenv(EnvAllowHostFallback, "")

	loc := NewLocator(emptyRuntime)
	if claude := loc.ResolveClaudeCLI(); claude.Ready || claude.Source != "missing" {
		t.Fatalf("expected isolated missing claude-cli without host PATH fallback, got %+v", claude)
	}
	if codex := loc.ResolveCodexCLI(); codex.Ready || codex.Source != "missing" {
		t.Fatalf("expected isolated missing codex-cli without host PATH fallback, got %+v", codex)
	}
	if cc := loc.ResolveCCSwitch(); !cc.Ready || cc.Source != "builtin" {
		t.Fatalf("expected builtin isolated cc-switch (never host PATH), got %+v", cc)
	}
}
