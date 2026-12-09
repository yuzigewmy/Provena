package executor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxDeliverableBytes = 5 << 20
	maxHarvestArtifactBytes    = 16 << 20
	maxHarvestArtifacts        = 40
)

// HarvestSandbox extracts formal deliverables (out/deliverable.md, out/blackboard-patch.json,
// out/discovered-citations.json, out/artifacts/*) and changed workspace text files from
// a finished sandbox. Materials under materials/ are NEVER harvested back (§5.3, §5.4).
func HarvestSandbox(staged *StagedSandbox, spec TaskSpec, result *ExecResult) error {
	if staged == nil || result == nil {
		return nil
	}
	// 1. Sealed evaluator SHA-256 anti-tamper check BEFORE accepting any output.
	if err := staged.VerifySealedScripts(); err != nil {
		return err
	}

	limit := spec.MaxOutputBytes
	if limit <= 0 {
		limit = defaultMaxDeliverableBytes
	}

	// 2. Main deliverable: prefer out/deliverable.md written inside sandbox.
	deliverablePath := filepath.Join(staged.WorkDir, "out", "deliverable.md")
	if raw, err := os.ReadFile(deliverablePath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if len(raw) > limit {
			return fmt.Errorf("%w: out/deliverable.md is %d bytes (limit %d)", ErrOutputLimitExceeded, len(raw), limit)
		}
		if !utf8.Valid(raw) {
			return fmt.Errorf("out/deliverable.md is not valid UTF-8")
		}
		result.Deliverable = string(raw)
		result.DeliverablePath = "out/deliverable.md"
	}

	// 3. Optional blackboard patch proposal: out/blackboard-patch.json.
	patchPath := filepath.Join(staged.WorkDir, "out", "blackboard-patch.json")
	if raw, err := os.ReadFile(patchPath); err == nil && len(raw) > 0 && len(raw) <= 512<<10 && json.Valid(raw) {
		result.BlackboardPatchJSON = raw
	}

	// 4. Optional web-discovered citations: out/discovered-citations.json.
	citePath := filepath.Join(staged.WorkDir, "out", "discovered-citations.json")
	if raw, err := os.ReadFile(citePath); err == nil && len(raw) > 0 && len(raw) <= 1<<20 {
		var discovered []DiscoveredCitation
		if err := json.Unmarshal(raw, &discovered); err == nil {
			result.DiscoveredCitations = discovered
		} else {
			var wrapper struct {
				Citations []DiscoveredCitation `json:"citations"`
				Items     []DiscoveredCitation `json:"items"`
			}
			if err := json.Unmarshal(raw, &wrapper); err == nil {
				if len(wrapper.Citations) > 0 {
					result.DiscoveredCitations = wrapper.Citations
				} else {
					result.DiscoveredCitations = wrapper.Items
				}
			}
		}
	}

	// 5. Companion computation & figure artifacts under out/artifacts/.
	artifactsRoot := filepath.Join(staged.WorkDir, "out", "artifacts")
	if info, err := os.Stat(artifactsRoot); err == nil && info.IsDir() {
		var artifacts []HarvestedArtifact
		_ = filepath.WalkDir(artifactsRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || len(artifacts) >= maxHarvestArtifacts {
				return nil
			}
			fi, err := d.Info()
			if err != nil || fi.Size() == 0 || fi.Size() > maxHarvestArtifactBytes {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(artifactsRoot, p)
			if err != nil {
				return nil
			}
			sum := sha256.Sum256(data)
			artifacts = append(artifacts, HarvestedArtifact{
				RelPath: filepath.ToSlash(rel),
				SHA256:  hex.EncodeToString(sum[:]),
				Size:    int64(len(data)),
				Content: data,
			})
			return nil
		})
		result.Artifacts = artifacts
	}

	// 6. Updated writable workspace snapshots (e.g. research/claim-ledger.md, network-dataset-card.md).
	if spec.Sandbox == SandboxWorkspaceWrite {
		wsRoot := filepath.Join(staged.WorkDir, "workspace")
		var updated []VersionedFile
		_ = filepath.WalkDir(wsRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil || fi.Size() > defaultMaxDeliverableBytes {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil || !utf8.Valid(data) {
				return nil
			}
			rel, err := filepath.Rel(wsRoot, p)
			if err != nil {
				return nil
			}
			slashRel := filepath.ToSlash(rel)
			sum := sha256.Sum256(data)
			hexSum := hex.EncodeToString(sum[:])
			if prev, existed := staged.InitialFiles[slashRel]; existed && prev == hexSum {
				return nil
			}
			updated = append(updated, VersionedFile{
				Path:    slashRel,
				SHA256:  hexSum,
				Content: string(data),
			})
			return nil
		})
		result.UpdatedWorkspace = updated
	}
	return nil
}
