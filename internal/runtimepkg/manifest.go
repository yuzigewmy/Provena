// Package runtimepkg resolves and verifies Provena's batteries-included runtime/
// bundle (portable Node LTS, claude-cli, codex-cli, and cc-switch) with smooth
// source-development fallback to PATH.
package runtimepkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	ManifestFilename = "manifest.json"

	ComponentNode      = "node"
	ComponentClaudeCLI = "claude-cli"
	ComponentCodexCLI  = "codex-cli"
	ComponentCCSwitch  = "cc-switch"
)

// ComponentEntry records a locked component inside runtime/manifest.json.
type ComponentEntry struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	RelPath string `json:"relPath"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size,omitempty"`
}

// Manifest is the integrity inventory stored at runtime/manifest.json.
type Manifest struct {
	SchemaVersion int                       `json:"schemaVersion"`
	Platform      string                    `json:"platform"`
	Arch          string                    `json:"arch"`
	GeneratedAt   string                    `json:"generatedAt"`
	Components    map[string]ComponentEntry `json:"components"`
}

// LoadManifest reads and validates runtime/manifest.json from runtimeDir.
// If the file does not exist, it returns (nil, os.ErrNotExist).
func LoadManifest(runtimeDir string) (*Manifest, error) {
	if strings.TrimSpace(runtimeDir) == "" {
		return nil, os.ErrNotExist
	}
	manifestPath := filepath.Join(runtimeDir, ManifestFilename)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse runtime manifest: %w", err)
	}
	if m.SchemaVersion <= 0 {
		return nil, errors.New("runtime manifest missing positive schemaVersion")
	}
	if m.Components == nil {
		m.Components = map[string]ComponentEntry{}
	}
	return &m, nil
}

// WriteManifest writes runtime/manifest.json atomically with stable formatting.
func WriteManifest(runtimeDir string, m Manifest) error {
	if m.SchemaVersion <= 0 {
		m.SchemaVersion = 1
	}
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	dest := filepath.Join(runtimeDir, ManifestFilename)
	tmp, err := os.CreateTemp(runtimeDir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

// VerifyFileSHA256 computes a file's SHA-256 hex digest and checks it against
// expectedHex (case-insensitive). If expectedHex is empty, ok is true when readable.
func VerifyFileSHA256(filePath, expectedHex string) (actualHex string, size int64, ok bool, err error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, false, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, false, err
	}
	actualHex = hex.EncodeToString(h.Sum(nil))
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if expected == "" {
		return actualHex, n, true, nil
	}
	return actualHex, n, actualHex == expected, nil
}
