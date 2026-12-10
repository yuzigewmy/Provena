package executor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type SubprocessEnvInput struct {
	ParentEnv       []string
	SandboxHomeDir  string
	TempDir         string
	ExtraPathDirs   []string
	ProjectedVars   map[string]string // e.g. CLAUDE_CONFIG_DIR or CODEX_HOME
	DisableNetwork  bool
}

// BuildSubprocessEnv constructs a strictly sanitized environment slice for CLI subprocesses.
// All host API keys, Provena RESEARCH_* secrets, and global user credentials are stripped;
// HOME/USERPROFILE are isolated inside SandboxHomeDir so global ~/.claude and ~/.codex remain untouched.
func BuildSubprocessEnv(in SubprocessEnvInput) []string {
	allowedSystemKeys := map[string]bool{
		"SYSTEMROOT":             true,
		"SYSTEMDRIVE":            true,
		"WINDIR":                 true,
		"COMSPEC":                true,
		"PATHEXT":                true,
		"PROCESSOR_ARCHITECTURE": true,
		"NUMBER_OF_PROCESSORS":   true,
		"OS":                     true,
		"LANG":                   true,
		"LC_ALL":                 true,
		"LC_CTYPE":               true,
		"TZ":                     true,
	}

	var hostPath string
	clean := make([]string, 0, 28)
	for _, entry := range in.ParentEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if upper == "PATH" {
			hostPath = v
			continue
		}
		if allowedSystemKeys[upper] {
			clean = append(clean, k+"="+v)
		}
	}

	pathParts := make([]string, 0, len(in.ExtraPathDirs)+1)
	for _, dir := range in.ExtraPathDirs {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			pathParts = append(pathParts, trimmed)
		}
	}
	if hostPath != "" {
		pathParts = append(pathParts, hostPath)
	}
	if len(pathParts) > 0 {
		clean = append(clean, "PATH="+strings.Join(pathParts, string(os.PathListSeparator)))
	}

	if in.SandboxHomeDir != "" {
		appData := filepath.Join(in.SandboxHomeDir, "AppData", "Roaming")
		localAppData := filepath.Join(in.SandboxHomeDir, "AppData", "Local")
		_ = os.MkdirAll(appData, 0o700)
		_ = os.MkdirAll(localAppData, 0o700)
		clean = append(clean,
			"HOME="+in.SandboxHomeDir,
			"USERPROFILE="+in.SandboxHomeDir,
			"XDG_CONFIG_HOME="+filepath.Join(in.SandboxHomeDir, ".config"),
			"XDG_CACHE_HOME="+filepath.Join(in.SandboxHomeDir, ".cache"),
		)
		if runtime.GOOS == "windows" {
			clean = append(clean,
				"APPDATA="+appData,
				"LOCALAPPDATA="+localAppData,
			)
		}
	}

	if in.TempDir != "" {
		clean = append(clean,
			"TEMP="+in.TempDir,
			"TMP="+in.TempDir,
			"TMPDIR="+in.TempDir,
		)
	}

	// Non-interactive terminal discipline: prevent any interactive prompt hang.
	clean = append(clean,
		"CI=1",
		"TERM=dumb",
		"NO_COLOR=1",
		"FORCE_COLOR=0",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"DISABLE_AUTOUPDATER=1",
		"DISABLE_TELEMETRY=1",
	)

	if in.DisableNetwork {
		clean = append(clean,
			"NO_PROXY=127.0.0.1,localhost",
			"no_proxy=127.0.0.1,localhost",
			"HTTP_PROXY=http://127.0.0.1:1",
			"HTTPS_PROXY=http://127.0.0.1:1",
		)
	}

	for k, v := range in.ProjectedVars {
		upper := strings.ToUpper(strings.TrimSpace(k))
		if upper == "" {
			continue
		}
		clean = append(clean, k+"="+v)
	}
	return clean
}

const DefaultIdleWatchdogTimeout = 180 * time.Second

// IdleWatchdog monitors both live stream activity and work directory file mtimes,
// firing onIdle if neither advances within timeout.
type IdleWatchdog struct {
	timeout  time.Duration
	watchDir string
	lastNano atomic.Int64
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
	timedOut atomic.Bool
}

func StartIdleWatchdog(ctx context.Context, timeout time.Duration, watchDir string, onIdle func()) *IdleWatchdog {
	if timeout <= 0 {
		timeout = DefaultIdleWatchdogTimeout
	}
	w := &IdleWatchdog{
		timeout:  timeout,
		watchDir: watchDir,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	w.Touch()

	checkInterval := min(max(timeout/4, 15*time.Millisecond), 2*time.Second)
	go func() {
		defer close(w.doneCh)
		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()
		lastDirMtime := latestDirMtime(watchDir)

		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-ticker.C:
				if dirMtime := latestDirMtime(watchDir); dirMtime.After(lastDirMtime) {
					lastDirMtime = dirMtime
					w.Touch()
					continue
				}
				elapsed := time.Duration(time.Now().UnixNano() - w.lastNano.Load())
				if elapsed >= w.timeout {
					w.timedOut.Store(true)
					if onIdle != nil {
						onIdle()
					}
					return
				}
			}
		}
	}()
	return w
}

func (w *IdleWatchdog) Touch() {
	if w != nil {
		w.lastNano.Store(time.Now().UnixNano())
	}
}

func (w *IdleWatchdog) TimedOut() bool {
	return w != nil && w.timedOut.Load()
}

func (w *IdleWatchdog) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	<-w.doneCh
}

func latestDirMtime(root string) time.Time {
	if strings.TrimSpace(root) == "" {
		return time.Time{}
	}
	var latest time.Time
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		return nil
	})
	return latest
}
