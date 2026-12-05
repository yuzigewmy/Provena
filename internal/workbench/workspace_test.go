package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceConflictAndRestore(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		t.Helper()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	project, _, err := s.createProject(context.Background(), createProjectInput{RequestID: "test-project", Title: "河流记录", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	base := projectsPath + "/" + project.ProjectID + "/files"
	handler := NewHandler(s, nil, HandlerConfig{})
	request := func(method, path string, input any, status int, output any) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1"+base+path, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), output); err != nil {
			t.Fatal(err)
		}
	}
	const name = "paper/main.md"
	save := func(content, baseHash string, status int, output any) {
		t.Helper()
		request(http.MethodPut, "/text", map[string]string{"path": name, "content": content, "baseSha256": baseHash}, status, output)
	}
	var first, second, restored, current WorkspaceDocument
	save("# 初稿\n水温为 18°C。", "", http.StatusOK, &first)
	save("# 修订稿\n水温为 19°C。", first.SHA256, http.StatusOK, &second)
	var rejected struct{ Error apiError }
	save("另一页里的草稿", first.SHA256, http.StatusConflict, &rejected)
	if rejected.Error.Code != "REVISION_CONFLICT" {
		t.Fatalf("unexpected conflict: %+v", rejected)
	}
	request(http.MethodPost, "/versions/"+first.VersionID+"/restore", map[string]string{"baseSha256": second.SHA256}, http.StatusOK, &restored)
	if restored.VersionID == first.VersionID || restored.Content != first.Content || restored.SHA256 != first.SHA256 {
		t.Fatalf("restore should publish the first content as a new version: %+v", restored)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	handler = NewHandler(open(), nil, HandlerConfig{})
	request(http.MethodGet, "/text?path=paper%2Fmain.md", nil, http.StatusOK, &current)
	var versions struct{ Items []WorkspaceFile }
	request(http.MethodGet, "/versions?path=paper%2Fmain.md", nil, http.StatusOK, &versions)
	if current.VersionID != restored.VersionID || len(versions.Items) != 3 || versions.Items[1].VersionID != second.VersionID {
		t.Fatalf("reopening changed current or historical versions: %+v, %+v", current, versions)
	}
}

func TestWordExtractConflictRollbackAndImageValidation(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	project, _, err := store.createProject(ctx, createProjectInput{RequestID: "word-extract-guard", Title: "Word 提取回归", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/existing.md", "", "# Existing\n"); err != nil {
		t.Fatal(err)
	}

	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var goodPNG bytes.Buffer
	if err := png.Encode(&goodPNG, img); err != nil {
		t.Fatal(err)
	}
	buildDocx := func(docXML string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		write := func(name string, data []byte) {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		write("word/_rels/document.xml.rels", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="media/good.png"/>
  <Relationship Id="rId2" Target="media/bad.png"/>
</Relationships>`))
		write("word/media/good.png", goodPNG.Bytes())
		write("word/media/bad.png", []byte("not-a-valid-png"))
		write("word/document.xml", []byte(docXML))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	validDocx := buildDocx(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
  xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
  xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>正文内容</w:t></w:r></w:p>
    <w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>
    <w:p><w:r><w:drawing><a:blip r:embed="rId2"/></w:drawing></w:r></w:p>
  </w:body>
</w:document>`)

	handler := NewHandler(store, nil, HandlerConfig{})
	extractURL := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID + "/files/extract-word"

	// 1. Existing target path conflicts upfront without creating orphan materials.
	conflictRec := httptest.NewRecorder()
	handler.ServeHTTP(conflictRec, httptest.NewRequestWithContext(ctx, http.MethodPost,
		extractURL+"?path="+url.QueryEscape("paper/existing.md"), bytes.NewReader(validDocx)))
	if conflictRec.Code != http.StatusConflict || !strings.Contains(conflictRec.Body.String(), "REVISION_CONFLICT") {
		t.Fatalf("expected 409 REVISION_CONFLICT, got %d: %s", conflictRec.Code, conflictRec.Body)
	}
	if mats, err := store.listMaterials(ctx, project.ProjectID, "", 0, 10); err != nil || len(mats) != 0 {
		t.Fatalf("conflict extract leaked materials: %+v (%v)", mats, err)
	}

	// 2. Broken document XML after saving an image must roll back newly created materials.
	brokenDocx := buildDocx(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
  xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
  xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <w:body>
    <w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>
    <w:p><w:r><w:t>broken</broken>
  </w:body>
</w:document>`)
	brokenRec := httptest.NewRecorder()
	handler.ServeHTTP(brokenRec, httptest.NewRequestWithContext(ctx, http.MethodPost,
		extractURL+"?path="+url.QueryEscape("paper/broken.md"), bytes.NewReader(brokenDocx)))
	if brokenRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for broken docx, got %d: %s", brokenRec.Code, brokenRec.Body)
	}
	if mats, err := store.listMaterials(ctx, project.ProjectID, "", 0, 10); err != nil || len(mats) != 0 {
		t.Fatalf("failed extract leaked orphan materials: %+v (%v)", mats, err)
	}

	// 3. Valid extract saves valid PNG (previewable 200) and degrades corrupt PNG to placeholder.
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, httptest.NewRequestWithContext(ctx, http.MethodPost,
		extractURL+"?path="+url.QueryEscape("paper/fresh.md"), bytes.NewReader(validDocx)))
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid docx, got %d: %s", okRec.Code, okRec.Body)
	}
	var extracted struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &extracted); err != nil {
		t.Fatal(err)
	}
	mats, err := store.listMaterials(ctx, project.ProjectID, "", 0, 10)
	if err != nil || len(mats) != 1 {
		t.Fatalf("expected exactly 1 valid extracted image material, got %+v (%v)", mats, err)
	}
	if !strings.Contains(extracted.Content, "material:"+mats[0].MaterialID) ||
		!strings.Contains(extracted.Content, "未通过图片预览校验") {
		t.Fatalf("unexpected extracted markdown:\n%s", extracted.Content)
	}
	imgRec := httptest.NewRecorder()
	handler.ServeHTTP(imgRec, httptest.NewRequestWithContext(ctx, http.MethodGet,
		"http://127.0.0.1"+projectsPath+"/"+project.ProjectID+"/materials/"+mats[0].MaterialID+"/image-preview", nil))
	if imgRec.Code != http.StatusOK || imgRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("extracted image preview failed: %d %s", imgRec.Code, imgRec.Header().Get("Content-Type"))
	}
}

func TestDeleteWorkspaceFileAndMaterialActiveTaskGuards(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	project, _, err := store.createProject(ctx, createProjectInput{RequestID: "busy-guard", Title: "删除并发守卫", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper/main.md", "", "# Hello\nWorld\n")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(createdAtLayout)
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO latex_pdf_artifacts (artifact_id, project_id, source_version_id, source_path, source_sha256, preset, pdf_filename, pdf_sha256, pdf_size, created_at)
		VALUES ('pdf-art-1', ?, ?, 'paper/main.md', ?, 'zh_article', 'main.pdf', ?, 12, ?)
	`, project.ProjectID, doc.VersionID, doc.SHA256, doc.SHA256, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO tasks (project_id, task_id, instruction, revision, status, created_at, selection_edit, inputs_json)
		VALUES (?, 'sel-task-1', 'polish', 1, 'QUEUED', ?, 1, '[]')
	`, project.ProjectID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO selection_edits (project_id, task_id, request_id, source_version_id, start_byte, end_byte, original)
		VALUES (?, 'sel-task-1', 'sel-req-1', ?, 0, 5, '# Hel')
	`, project.ProjectID, doc.VersionID); err != nil {
		t.Fatal(err)
	}

	handler := NewHandler(store, nil, HandlerConfig{})
	delFileURL := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID + "/files/text?path=" + url.QueryEscape("paper/main.md")

	busyFile := httptest.NewRecorder()
	handler.ServeHTTP(busyFile, httptest.NewRequestWithContext(ctx, http.MethodDelete, delFileURL, nil))
	if busyFile.Code != http.StatusConflict || !strings.Contains(busyFile.Body.String(), "FILE_BUSY") {
		t.Fatalf("expected 409 FILE_BUSY during active selection_edit, got %d: %s", busyFile.Code, busyFile.Body)
	}

	if _, err := store.db.ExecContext(ctx, `UPDATE tasks SET status = 'SUCCEEDED' WHERE project_id = ? AND task_id = 'sel-task-1'`, project.ProjectID); err != nil {
		t.Fatal(err)
	}
	okFile := httptest.NewRecorder()
	handler.ServeHTTP(okFile, httptest.NewRequestWithContext(ctx, http.MethodDelete, delFileURL, nil))
	if okFile.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting idle workspace file, got %d: %s", okFile.Code, okFile.Body)
	}
	var artifactCount int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM latex_pdf_artifacts WHERE project_id = ? AND source_path = 'paper/main.md'`, project.ProjectID).Scan(&artifactCount); err != nil || artifactCount != 0 {
		t.Fatalf("expected latex_pdf_artifacts cleaned up on file delete, got count=%d err=%v", artifactCount, err)
	}

	// Material deletion guard during active image_reviews task.
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	mat, _, err := store.saveMaterial(ctx, project.ProjectID, "fig.png", bytes.NewReader(pngBuf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO tasks (project_id, task_id, instruction, revision, status, created_at, kind, inputs_json)
		VALUES (?, 'img-rev-1', 'check figure', 1, 'RUNNING', ?, 'image-review', '[]')
	`, project.ProjectID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO image_reviews (project_id, task_id, material_id, source_sha256, rule_revision)
		VALUES (?, 'img-rev-1', ?, ?, 1)
	`, project.ProjectID, mat.MaterialID, mat.SHA256); err != nil {
		t.Fatal(err)
	}

	delMatURL := "http://127.0.0.1" + projectsPath + "/" + project.ProjectID + "/materials/" + mat.MaterialID
	busyMat := httptest.NewRecorder()
	handler.ServeHTTP(busyMat, httptest.NewRequestWithContext(ctx, http.MethodDelete, delMatURL, nil))
	if busyMat.Code != http.StatusConflict || !strings.Contains(busyMat.Body.String(), "MATERIAL_BUSY") {
		t.Fatalf("expected 409 MATERIAL_BUSY during active image_review, got %d: %s", busyMat.Code, busyMat.Body)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE tasks SET status = 'SUCCEEDED' WHERE project_id = ? AND task_id = 'img-rev-1'`, project.ProjectID); err != nil {
		t.Fatal(err)
	}
	okMat := httptest.NewRecorder()
	handler.ServeHTTP(okMat, httptest.NewRequestWithContext(ctx, http.MethodDelete, delMatURL, nil))
	if okMat.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting idle material, got %d: %s", okMat.Code, okMat.Body)
	}
}
