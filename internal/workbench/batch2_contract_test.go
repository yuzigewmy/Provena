package workbench

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStructuredPreviewEmptyZipAndEmptyCodeEmitEmptyArrays(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	project, _, err := store.createProject(ctx, createProjectInput{
		RequestID:  "struct-empty-p1",
		Title:      "Empty structured preview contract",
		TemplateID: "freeform",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{})

	// 1. Empty ZIP archive -> must serialize "entries":[]
	var emptyZip bytes.Buffer
	zw := zip.NewWriter(&emptyZip)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipMat, _, err := store.saveMaterial(ctx, project.ProjectID, "empty.zip", bytes.NewReader(emptyZip.Bytes()))
	if err != nil {
		t.Fatal(err)
	}

	// 2. Empty tar.gz archive -> must serialize "entries":[]
	var emptyTarGz bytes.Buffer
	gz := gzip.NewWriter(&emptyTarGz)
	tw := tar.NewWriter(gz)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	tgzMat, _, err := store.saveMaterial(ctx, project.ProjectID, "empty.tar.gz", bytes.NewReader(emptyTarGz.Bytes()))
	if err != nil {
		t.Fatal(err)
	}

	// 3. Empty code file (.py) -> must serialize "lines":[]
	pyMat, _, err := store.saveMaterial(ctx, project.ProjectID, "empty.py", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		matID     string
		wantSub   string
		forbidSub string
	}{
		{"empty_zip", zipMat.MaterialID, `"entries":[]`, `"lines":`},
		{"empty_tgz", tgzMat.MaterialID, `"entries":[]`, `"lines":`},
		{"empty_py", pyMat.MaterialID, `"lines":[]`, `"entries":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID + "/materials/" + tc.matID + "/structured-preview"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, url, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET structured-preview = %d: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.wantSub) {
				t.Fatalf("response missing %s: %s", tc.wantSub, body)
			}
			if strings.Contains(body, tc.forbidSub) {
				t.Fatalf("response unexpectedly contained %s: %s", tc.forbidSub, body)
			}
		})
	}
}
