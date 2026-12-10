//go:build !windows

package executor

func ResolveSafeSandboxPath(path string) string {
	return path
}
