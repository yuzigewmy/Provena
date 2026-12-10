//go:build windows

package executor

import (
	"strings"
	"syscall"
	"unicode"
	"unsafe"
)

var procGetShortPathNameW = kernel32.NewProc("GetShortPathNameW")

// ResolveSafeSandboxPath converts Windows paths containing spaces or non-ASCII characters
// into 8.3 short paths when supported by the volume, preventing CLI/shell quoting breakage.
func ResolveSafeSandboxPath(path string) string {
	if !needsShortPath(path) {
		return path
	}
	utf16Path, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	n, _, _ := procGetShortPathNameW.Call(uintptr(unsafe.Pointer(utf16Path)), 0, 0)
	if n == 0 {
		return path
	}
	buf := make([]uint16, n+1)
	written, _, _ := procGetShortPathNameW.Call(
		uintptr(unsafe.Pointer(utf16Path)),
		uintptr(unsafe.Pointer(&buf[0])),
		n+1,
	)
	if written == 0 || written > n {
		return path
	}
	short := syscall.UTF16ToString(buf[:written])
	if strings.TrimSpace(short) == "" {
		return path
	}
	return short
}

func needsShortPath(path string) bool {
	for _, r := range path {
		if r == ' ' || r > unicode.MaxASCII {
			return true
		}
	}
	return false
}
