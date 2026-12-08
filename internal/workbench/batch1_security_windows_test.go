package workbench

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func buildZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWordVariantSaveConcurrentWithCacheClear(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	handler := NewHandler(store, nil, HandlerConfig{})
	body := []byte("PK\x03\x04word-variant-body-bytes")
	sum := sha256.Sum256(body)
	key := hex.EncodeToString(sum[:])
	rec := wordVariantRecord{
		ProjectID:    "p1",
		VersionID:    "v1",
		Filename:     "paper.docx",
		SourceSHA256: key,
		Preset:       "zh_paper",
		SHA256:       key,
		Size:         len(body),
		CreatedAt:    "2026-12-08T00:00:00Z",
	}

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if err := store.saveWordVariant(key, rec, body); err != nil {
					errs <- err
					return
				}
				_, _, _ = store.loadWordVariant("p1", "v1", key)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 4; j++ {
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/workspace-cache/clear", nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				errs <- fmt.Errorf("cache clear returned %d: %s", w.Code, w.Body.String())
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestLatexAndDocxSubprocessEnvIsolation(t *testing.T) {
	const leakedSecret = "audit-dummy-credential-must-not-leak"
	t.Setenv("RESEARCH_MODEL_API_KEY", leakedSecret)
	t.Setenv("RESEARCH_COMPUTE_NODE_TOKEN", leakedSecret)
	t.Setenv("RESEARCH_WEBPUSH_PRIVATE_KEY", leakedSecret)

	// 1. Unit check safeSubprocessEnv strips RESEARCH_* and arbitrary secrets.
	filtered := safeSubprocessEnv(append(os.Environ(), "CUSTOM_UNLISTED_TOKEN="+leakedSecret), latexSubprocessExtraEnv...)
	for _, entry := range filtered {
		if strings.Contains(entry, leakedSecret) || strings.HasPrefix(strings.ToUpper(entry), "RESEARCH_") {
			t.Fatalf("safeSubprocessEnv leaked restricted variable: %q", entry)
		}
	}

	// 2. Stub xelatex dumps its environment; verify secret is absent and TeX hardening vars are set.
	stubDir := t.TempDir()
	envOut := filepath.Join(stubDir, "tex-env.txt")
	var texStub string
	if runtime.GOOS == "windows" {
		texStub = filepath.Join(stubDir, "xelatex.cmd")
		script := fmt.Sprintf("@echo off\r\nset > %q\r\nexit /b 1\r\n", envOut)
		if err := os.WriteFile(texStub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		texStub = filepath.Join(stubDir, "xelatex")
		script := fmt.Sprintf("#!/bin/sh\nenv > %q\nexit 1\n", envOut)
		if err := os.WriteFile(texStub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, _, _ = compileLatexSource(t.Context(), texStub, `\documentclass{article}\begin{document}Hi\end{document}`, "", nil)
	dumped, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatalf("read tex stub env dump: %v", err)
	}
	dumpedStr := string(dumped)
	if strings.Contains(dumpedStr, leakedSecret) || strings.Contains(strings.ToUpper(dumpedStr), "RESEARCH_MODEL_API_KEY") {
		t.Fatalf("xelatex subprocess inherited secret env var:\n%s", dumpedStr)
	}
	for _, want := range []string{"openin_any=p", "openout_any=p", "shell_escape=f", "TEXINPUTS=.", "BIBINPUTS=."} {
		if !strings.Contains(dumpedStr, want) {
			t.Fatalf("xelatex subprocess missing %q in env:\n%s", want, dumpedStr)
		}
	}

	// 3. Stub DOCX renderer dumps its environment; verify secret is absent.
	docxEnvOut := filepath.Join(stubDir, "docx-env.txt")
	var docxStub string
	if runtime.GOOS == "windows" {
		docxStub = filepath.Join(stubDir, "render.cmd")
		script := fmt.Sprintf("@echo off\r\nset > %q\r\nexit /b 1\r\n", docxEnvOut)
		if err := os.WriteFile(docxStub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		docxStub = filepath.Join(stubDir, "render.sh")
		script := fmt.Sprintf("#!/bin/sh\nenv > %q\nexit 1\n", docxEnvOut)
		if err := os.WriteFile(docxStub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = renderDocxToPDF(t.Context(), "custom", docxStub, wordMaterialFixture(t, "Hello", "World"))
	docxDumped, err := os.ReadFile(docxEnvOut)
	if err != nil {
		t.Fatalf("read docx stub env dump: %v", err)
	}
	if strings.Contains(string(docxDumped), leakedSecret) || strings.Contains(strings.ToUpper(string(docxDumped)), "RESEARCH_MODEL_API_KEY") {
		t.Fatalf("docx renderer subprocess inherited secret env var:\n%s", string(docxDumped))
	}
}

func TestRenderMarkdownToLatexNeutralizesListingBreakout(t *testing.T) {
	md := "# Title\n\n```tex\n\\end{lstlisting}\n\\input{/etc/passwd}\n```\n"
	tex, _, _, _ := renderMarkdownToLatex(WorkspaceDocument{
		WorkspaceFile: WorkspaceFile{Path: "paper.md"},
		Content:       md,
	}, "zh_article", "", nil)
	// Raw breakout must not leave \input{/etc/passwd} outside a lstlisting block.
	idxInput := strings.Index(tex, `\input{/etc/passwd}`)
	if idxInput < 0 {
		t.Fatalf("expected code line to be preserved in tex:\n%s", tex)
	}
	before := tex[:idxInput]
	if strings.Count(before, `\begin{lstlisting}`) <= strings.Count(before, `\end{lstlisting}`) {
		t.Fatalf("listing breakout escaped lstlisting environment:\n%s", tex)
	}
}

func TestDocxPaginationRejectsMacrosAndExternalTemplate(t *testing.T) {
	baseDoc := []byte(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Hi</w:t></w:r></w:p></w:body></w:document>`)

	// 1. Macro-bearing DOCX must be rejected before invoking any renderer.
	macroDocx := buildZipBytes(t, map[string][]byte{
		"word/document.xml":   baseDoc,
		"word/vbaProject.bin": []byte("fake-macro-binary"),
	})
	if err := validateOOXMLArchive(macroDocx, 4096, 256<<20, false); err == nil || !strings.Contains(err.Error(), "宏") {
		t.Fatalf("expected VBA macro rejection, got: %v", err)
	}

	// 2. External attachedTemplate relationship must be rejected.
	extTemplateRels := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" Target="https://evil.example/tpl.dotm" TargetMode="External"/>
</Relationships>`)
	extDocx := buildZipBytes(t, map[string][]byte{
		"word/document.xml":           baseDoc,
		"word/_rels/settings.xml.rels": extTemplateRels,
	})
	if err := validateOOXMLArchive(extDocx, 4096, 256<<20, false); err == nil || !strings.Contains(err.Error(), "外部模板") {
		t.Fatalf("expected external template rejection, got: %v", err)
	}

	// 3. Normal clickable hyperlink TargetMode="External" must still be allowed.
	hyperlinkRels := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.org/paper" TargetMode="External"/>
</Relationships>`)
	okDocx := buildZipBytes(t, map[string][]byte{
		"word/document.xml":            baseDoc,
		"word/_rels/document.xml.rels": hyperlinkRels,
	})
	if err := validateOOXMLArchive(okDocx, 4096, 256<<20, true); err != nil {
		t.Fatalf("expected normal external hyperlink DOCX to pass, got: %v", err)
	}
}

func TestWordExportRejectsDotxAndUnsafeTemplate(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	project, _, err := store.createProject(ctx, createProjectInput{RequestID: "word-sec-p1", Title: "Word Template Sec", TemplateID: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.saveWorkspaceDocument(ctx, project.ProjectID, "paper.md", "", "# 标题\n\n正文内容。\n")
	if err != nil {
		t.Fatal(err)
	}

	// 1. .dotx must be rejected with 422 FORMAT_UNSUPPORTED before touching python.
	dotxMat, _, err := store.saveMaterial(ctx, project.ProjectID, "school.dotx", bytes.NewReader(wordMaterialFixture(t, "Template", "{{body}}")))
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{WordPython: "nonexistent-python"})
	route := fmt.Sprintf("http://127.0.0.1%s/%s/files/versions/%s/word", projectsPath, project.ProjectID, doc.VersionID)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, route, strings.NewReader(fmt.Sprintf(`{"preset":"zh_paper","templateMaterialId":%q}`, dotxMat.MaterialID)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "FORMAT_UNSUPPORTED") {
		t.Fatalf("dotx template = %d %s, want 422 FORMAT_UNSUPPORTED", rec.Code, rec.Body.String())
	}

	// 2. .docx missing word/document.xml or containing VBA macro must be rejected with 422 INVALID_TEMPLATE.
	badDocx := buildZipBytes(t, map[string][]byte{
		"word/vbaProject.bin": []byte("macro"),
	})
	badMat, _, err := store.saveMaterial(ctx, project.ProjectID, "macro.docx", bytes.NewReader(badDocx))
	if err != nil {
		t.Fatal(err)
	}
	req2 := httptest.NewRequestWithContext(ctx, http.MethodPost, route, strings.NewReader(fmt.Sprintf(`{"preset":"zh_paper","templateMaterialId":%q}`, badMat.MaterialID)))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnprocessableEntity || !strings.Contains(rec2.Body.String(), "INVALID_TEMPLATE") {
		t.Fatalf("macro docx template = %d %s, want 422 INVALID_TEMPLATE", rec2.Code, rec2.Body.String())
	}
}
