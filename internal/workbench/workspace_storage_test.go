package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceStorageReportsManagedFileSizes(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "流域资料库")
	store, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()
	project, _, err := store.createProject(ctx, createProjectInput{RequestID: "create", Title: "采样记录", TemplateID: "freeform"})
	if err != nil {
		t.Fatal(err)
	}
	const source = "# 观测记录\n"
	if _, _, err := store.saveMaterial(ctx, project.ProjectID, "记录.md", strings.NewReader(source)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/记录.md", "", source); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.objectsDir, ".upload-pending"), []byte("仅用于测试"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "local-settings.txt"), []byte("本机设置样例"), 0o600); err != nil {
		t.Fatal(err)
	}

	handler := NewHandler(store, nil, HandlerConfig{})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/v1/workspace-storage", nil))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("workspace storage response: %d %s", response.Code, response.Body)
	}
	var usage struct {
		Directory     string
		SchemaVersion int
		DatabaseBytes int64
		ObjectBytes   int64
		ObjectCount   int
		TotalBytes    int64
	}
	if err := json.Unmarshal(response.Body.Bytes(), &usage); err != nil {
		t.Fatal(err)
	}
	var databaseBytes int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(filepath.Join(directory, workspaceDatabase+suffix))
		if err != nil {
			t.Fatal(err)
		}
		databaseBytes += info.Size()
	}
	if usage.Directory != directory || usage.SchemaVersion != workspaceSchemaVersion || usage.DatabaseBytes != databaseBytes ||
		usage.ObjectBytes != int64(len(source)) || usage.ObjectCount != 1 || usage.TotalBytes != databaseBytes+int64(len(source)) {
		t.Fatalf("workspace storage did not measure the database and single stored object: %+v", usage)
	}
}

func TestWorkspaceStorageAndCacheClearCoversAllCaches(t *testing.T) {
	directory := t.TempDir()
	store, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	digest := strings.Repeat("a", 64)
	cacheFiles := map[string][]byte{
		filepath.Join(directory, softwarePDFCacheDirectory, digest+softwarePDFCacheSuffix): []byte("%PDF-1.4 software"),
		filepath.Join(directory, wordVariantCacheDir, digest+".docx"):                      []byte("PK\x03\x04wordcache"),
		filepath.Join(directory, docxPagesCacheDir, digest+".pdf"):                         []byte("%PDF-1.4 docxpages"),
	}
	var wantBytes int64
	for path, data := range cacheFiles {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		wantBytes += int64(len(data))
	}

	handler := NewHandler(store, nil, HandlerConfig{})
	getUsage := func() workspaceStorage {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/v1/workspace-storage", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET workspace-storage = %d: %s", rec.Code, rec.Body)
		}
		var out workspaceStorage
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	before := getUsage()
	if before.CacheBytes != wantBytes || before.CacheCount != len(cacheFiles) || before.CacheUnavailable {
		t.Fatalf("unexpected cache usage before clear: %+v (want bytes=%d count=%d)", before, wantBytes, len(cacheFiles))
	}

	clearRec := httptest.NewRecorder()
	handler.ServeHTTP(clearRec, httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/workspace-cache/clear", nil))
	if clearRec.Code != http.StatusOK {
		t.Fatalf("POST workspace-cache/clear = %d: %s", clearRec.Code, clearRec.Body)
	}
	var cleared struct {
		RemovedCount int   `json:"removedCount"`
		RemovedBytes int64 `json:"removedBytes"`
	}
	if err := json.Unmarshal(clearRec.Body.Bytes(), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.RemovedCount != len(cacheFiles) || cleared.RemovedBytes != wantBytes {
		t.Fatalf("unexpected cache clear result: %+v (want count=%d bytes=%d)", cleared, len(cacheFiles), wantBytes)
	}
	after := getUsage()
	if after.CacheBytes != 0 || after.CacheCount != 0 {
		t.Fatalf("expected zero cache after clear, got %+v", after)
	}
}
