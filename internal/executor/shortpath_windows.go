//go:build windows

package executor

import (
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/sys/windows"
)

// ResolveSpaceSafePath converts Windows paths containing spaces or non-ASCII
// characters into 8.3 short paths (GetShortPathNameW) to avoid CLI/Python
// quoting failures (inspired by Claude Scholar cross-platform hardening).
func ResolveSpaceSafePath(dir string) string {
	abs := dir
	if resolved, err := filepath.Abs(dir); err == nil {
		abs = resolved
	}
	needsShort := strings.ContainsRune(abs, ' ')
	if !needsShort {
		for _, r := range abs {
			if r > unicode.MaxASCII {
				needsShort = true
				break
			}
		}
	}
	if !needsShort {
		return abs
	}
	inPtr, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return abs
	}
	buf := make([]uint16, max(260, len(abs)+64))
	n, err := windows.GetShortPathName(inPtr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return abs
	}
	if int(n) > len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetShortPathName(inPtr, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return abs
		}
	}
	return windows.UTF16ToString(buf[:n])
}
