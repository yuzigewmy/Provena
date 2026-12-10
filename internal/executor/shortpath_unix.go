//go:build !windows

package executor

import "path/filepath"

// ResolveSpaceSafePath returns an absolute cleaned path on Unix systems.
func ResolveSpaceSafePath(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}
