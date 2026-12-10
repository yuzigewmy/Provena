package executor

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const DefaultIdleTimeout = 180 * time.Second

// IdleWatchdog cancels a child context when neither JSONL stream events nor
// sandbox file mtimes advance for idleTimeout.
type IdleWatchdog struct {
	idleTimeout time.Duration
	workDir     string
	lastActive  atomic.Int64
	triggered   atomic.Bool
	stopOnce    sync.Once
	stopCh      chan struct{}
}

// StartIdleWatchdog returns a child context that cancels if the run stays
// completely silent for idleTimeout. Call Touch() on every stream event.
func StartIdleWatchdog(parent context.Context, idleTimeout time.Duration, workDir string) (context.Context, *IdleWatchdog, context.CancelFunc) {
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	ctx, cancel := context.WithCancel(parent)
	w := &IdleWatchdog{
		idleTimeout: idleTimeout,
		workDir:     workDir,
		stopCh:      make(chan struct{}),
	}
	w.Touch()

	checkInterval := idleTimeout / 6
	if checkInterval < 50*time.Millisecond {
		checkInterval = 50 * time.Millisecond
	}
	if checkInterval > 5*time.Second {
		checkInterval = 5 * time.Second
	}

	go func() {
		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()
		lastMod := latestDirModTime(workDir)
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-ticker.C:
				if workDir != "" {
					if curMod := latestDirModTime(workDir); curMod.After(lastMod) {
						lastMod = curMod
						w.Touch()
					}
				}
				last := time.Unix(0, w.lastActive.Load())
				if time.Since(last) >= w.idleTimeout {
					w.triggered.Store(true)
					cancel()
					return
				}
			}
		}
	}()

	stop := func() {
		w.stopOnce.Do(func() {
			close(w.stopCh)
		})
		cancel()
	}
	return ctx, w, stop
}

// Touch records fresh stream or filesystem activity.
func (w *IdleWatchdog) Touch() {
	if w == nil {
		return
	}
	w.lastActive.Store(time.Now().UnixNano())
}

// Triggered reports whether the watchdog fired an idle timeout cancellation.
func (w *IdleWatchdog) Triggered() bool {
	return w != nil && w.triggered.Load()
}

func latestDirModTime(root string) time.Time {
	if root == "" {
		return time.Time{}
	}
	var latest time.Time
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "materials" {
				return filepath.SkipDir
			}
		}
		if info, statErr := d.Info(); statErr == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		return nil
	})
	if info, err := os.Stat(root); err == nil && info.ModTime().After(latest) {
		latest = info.ModTime()
	}
	return latest
}
