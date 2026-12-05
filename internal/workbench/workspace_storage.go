package workbench

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type workspaceStorage struct {
	Directory        string `json:"directory"`
	SchemaVersion    int    `json:"schemaVersion"`
	DatabaseBytes    int64  `json:"databaseBytes"`
	ObjectBytes      int64  `json:"objectBytes"`
	ObjectCount      int    `json:"objectCount"`
	CacheBytes       int64  `json:"cacheBytes"`
	CacheCount       int    `json:"cacheCount"`
	CacheUnavailable bool   `json:"cacheUnavailable,omitempty"`
	TotalBytes       int64  `json:"totalBytes"`
}

func (s *Store) handleWorkspaceStorage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.workspaceStorage(r.Context())
	if err != nil {
		log.Printf("workspace storage: %v", err)
		writeError(w, http.StatusInternalServerError, "WORKSPACE_STORAGE_FAILED", "暂时无法读取资料库用量，请重试。")
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (s *Store) workspaceStorage(ctx context.Context) (workspaceStorage, error) {
	directory := filepath.Dir(s.objectsDir)
	usage := workspaceStorage{Directory: directory, SchemaVersion: workspaceSchemaVersion}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(filepath.Join(directory, workspaceDatabase+suffix))
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return workspaceStorage{}, err
		}
		usage.DatabaseBytes += info.Size()
	}

	entries, err := os.ReadDir(s.objectsDir)
	if err != nil {
		return workspaceStorage{}, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return workspaceStorage{}, err
		}
		if !entry.Type().IsRegular() || !validObjectDigest(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return workspaceStorage{}, err
		}
		usage.ObjectBytes += info.Size()
		usage.ObjectCount++
	}
	cache, err := s.softwarePDFCacheUsage(ctx, false)
	if err := ctx.Err(); err != nil {
		return workspaceStorage{}, err
	}
	if err != nil {
		usage.CacheUnavailable = true
	} else {
		usage.CacheBytes, usage.CacheCount = cache.bytes, cache.count
	}
	if root, rootErr := os.OpenRoot(directory); rootErr == nil {
		defer root.Close()
		for _, spec := range []struct {
			dir      string
			suffixes []string
			lock     bool
		}{
			{wordVariantCacheDir, []string{".docx", ".json"}, false},
			{docxPagesCacheDir, []string{".pdf", ".json", ".receipt"}, true},
		} {
			if err := ctx.Err(); err != nil {
				return workspaceStorage{}, err
			}
			if spec.lock {
				s.docxPagesMu.Lock()
			}
			info, statErr := root.Lstat(spec.dir)
			if errors.Is(statErr, os.ErrNotExist) {
				if spec.lock {
					s.docxPagesMu.Unlock()
				}
				continue
			}
			if statErr != nil || !info.IsDir() {
				if spec.lock {
					s.docxPagesMu.Unlock()
				}
				usage.CacheUnavailable = true
				continue
			}
			sub, openErr := root.OpenRoot(spec.dir)
			if openErr != nil {
				if spec.lock {
					s.docxPagesMu.Unlock()
				}
				usage.CacheUnavailable = true
				continue
			}
			subEntries, readErr := fs.ReadDir(sub.FS(), ".")
			if readErr != nil {
				_ = sub.Close()
				if spec.lock {
					s.docxPagesMu.Unlock()
				}
				usage.CacheUnavailable = true
				continue
			}
			for _, entry := range subEntries {
				if !entry.Type().IsRegular() {
					continue
				}
				name := entry.Name()
				matched := false
				for _, suffix := range spec.suffixes {
					if key, ok := strings.CutSuffix(name, suffix); ok && validObjectDigest(key) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
				if fi, fiErr := sub.Lstat(name); fiErr == nil && fi.Mode().IsRegular() {
					usage.CacheBytes += fi.Size()
					usage.CacheCount++
				}
			}
			_ = sub.Close()
			if spec.lock {
				s.docxPagesMu.Unlock()
			}
		}
	}
	usage.TotalBytes = usage.DatabaseBytes + usage.ObjectBytes + usage.CacheBytes
	return usage, nil
}
