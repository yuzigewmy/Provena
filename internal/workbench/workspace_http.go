package workbench

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"research-agent/internal/wordread"
)

const (
	maxWorkspaceText   = 5 << 20
	maxWordImportBytes = 16 << 20
)

func (s *Store) registerWorkspace(mux *http.ServeMux, pdfFont string) {
	path := projectsPath + "/{id}/files"
	mux.HandleFunc("GET "+path, s.handleListWorkspace(false))
	mux.HandleFunc("GET "+path+"/text", s.handleWorkspaceText)
	mux.HandleFunc("PUT "+path+"/text", s.handleSaveWorkspace)
	mux.HandleFunc("DELETE "+path+"/text", s.handleDeleteWorkspaceFile)
	mux.HandleFunc("POST "+path+"/extract-word", s.handleExtractWordText)
	mux.HandleFunc(path+"/extract-word", methodNotAllowed("POST"))
	mux.HandleFunc("POST "+path+"/bundle", s.handleWorkspaceBundle)
	mux.HandleFunc(path+"/bundle", methodNotAllowed("POST"))
	mux.HandleFunc("POST "+path+"/bundle/preview", s.handleWorkspaceBundlePreview)
	mux.HandleFunc(path+"/bundle/preview", methodNotAllowed("POST"))
	mux.HandleFunc("GET "+path+"/versions", s.handleListWorkspace(true))
	mux.HandleFunc("GET "+path+"/versions/{versionId}", s.handleWorkspaceVersion)
	mux.HandleFunc("GET "+path+"/versions/{versionId}/download", s.handleDownloadWorkspaceVersion)
	catalog := projectsPath + "/{id}/artifacts"
	mux.HandleFunc("GET "+catalog, s.handleProjectArtifacts)
	mux.HandleFunc(catalog, methodNotAllowed("GET, HEAD"))
	mux.HandleFunc("GET "+path+"/versions/{versionId}/diagram.svg", s.handleDiagramSVG)
	mux.HandleFunc("GET "+path+"/versions/{versionId}/diagram.pdf", s.handleDiagramPDF(pdfFont))
	mux.HandleFunc("GET "+path+"/versions/{versionId}/html/preview", s.handleWorkspaceHTML(false))
	mux.HandleFunc("GET "+path+"/versions/{versionId}/html/download", s.handleWorkspaceHTML(true))
	mux.HandleFunc("POST "+path+"/versions/{versionId}/restore", s.handleRestoreWorkspace)
	evidence := path + "/versions/{versionId}/comparison-links"
	mux.HandleFunc("GET "+evidence, s.handleListManuscriptEvidence)
	mux.HandleFunc("POST "+evidence, s.handleCreateManuscriptEvidence)
	mux.HandleFunc(evidence, methodNotAllowed("GET, HEAD, POST"))
	evidenceReviews := path + "/versions/{versionId}/evidence-reviews"
	mux.HandleFunc("GET "+evidenceReviews, s.handleListEvidenceReviews)
	mux.HandleFunc("POST "+evidenceReviews, s.handleApplyEvidenceReview)
	mux.HandleFunc(evidenceReviews, methodNotAllowed("GET, HEAD, POST"))
	pdfEvidence := path + "/versions/{versionId}/pdf-links"
	mux.HandleFunc("GET "+pdfEvidence, s.handleListPDFEvidence)
	mux.HandleFunc("POST "+pdfEvidence, s.handleCreatePDFEvidence)
	mux.HandleFunc(pdfEvidence, methodNotAllowed("GET, HEAD, POST"))
	pdfCitation := pdfEvidence + "/{linkId}/citation"
	mux.HandleFunc("PUT "+pdfCitation, s.handleBindPDFEvidenceCitation)
	mux.HandleFunc(pdfCitation, methodNotAllowed("PUT"))
	s.registerWorkspaceBatchRestore(mux)
}

func validWorkspacePath(value string) bool {
	return len(value) <= 512 && value != "." && fs.ValidPath(value) &&
		!strings.ContainsAny(value, `\:`) && !strings.ContainsFunc(value, unicode.IsControl)
}

func validWorkspaceBase(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *Store) handleListWorkspace(history bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "文件列表查询参数无效。")
			return
		}
		var name string
		search := strings.TrimSpace(query.Get("q"))
		if (history && search != "") || len(search) > 512 || !utf8.ValidString(search) || strings.ContainsFunc(search, unicode.IsControl) {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "文件列表可按有效的路径文字搜索，最多 512 个 UTF-8 字节。")
			return
		}
		kind := query.Get("kind")
		if kind != "" && (history || (kind != "diagram" && kind != "markdown" && kind != "html" && kind != "csv")) {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择受支持的文件类型。")
			return
		}
		if history {
			name = query.Get("path")
			if !validWorkspacePath(name) {
				writeError(w, http.StatusBadRequest, "INVALID_PATH", "请输入项目内的相对路径，例如 paper/main.md。")
				return
			}
		}
		cursor, err := eventCursor(query.Get("cursor"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_CURSOR", "文件列表游标无效。")
			return
		}
		ctx, projectID := r.Context(), r.PathValue("id")
		if _, err := s.getProject(ctx, projectID); err != nil {
			writeWorkspaceError(w, "look up workspace project", err)
			return
		}
		const limit = 50
		items, err := s.listWorkspaceFiles(ctx, projectID, name, kind, search, cursor, limit+1)
		if err != nil {
			writeWorkspaceError(w, "list workspace files", err)
			return
		}
		var next string
		if len(items) > limit {
			next = strconv.FormatInt(items[limit-1].ordinal, 10)
			items = items[:limit]
		}
		writeJSON(w, http.StatusOK, struct {
			Items      []WorkspaceFile `json:"items"`
			NextCursor string          `json:"nextCursor,omitempty"`
		}{items, next})
	}
}

func (s *Store) handleExtractWordText(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if _, err := s.getProject(r.Context(), projectID); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	} else if err != nil {
		writeStoreError(w, "check project before word extract", err)
		return
	}
	if targetPath := r.URL.Query().Get("path"); targetPath != "" {
		if !validWorkspacePath(targetPath) {
			writeError(w, http.StatusBadRequest, "INVALID_PATH", "请输入项目内的相对路径，例如 paper/main.md。")
			return
		}
		if _, err := s.workspaceFile(r.Context(), projectID, targetPath); err == nil {
			writeError(w, http.StatusConflict, "REVISION_CONFLICT", "同名稿件已存在，请更换文件名后重新导入。")
			return
		} else if !errors.Is(err, sql.ErrNoRows) {
			writeStoreError(w, "check target path before word extract", err)
			return
		}
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Minute))
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWordImportBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "Word 文件大小不能超过 16 MiB。")
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "读取上传的 Word 文件失败。")
		return
	}
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "EMPTY_DOCUMENT", "上传的 Word 文件为空。")
		return
	}
	var createdMaterials []string
	var savedImageTargets []string
	rollbackMaterials := func() {
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), taskDBLimit)
		defer stop()
		for _, id := range createdMaterials {
			_ = s.deleteMaterial(cleanupCtx, projectID, id)
		}
	}
	result, err := wordread.ToMarkdown(r.Context(), bytes.NewReader(raw), int64(len(raw)), maxWorkspaceText-1, func(filename string, data []byte) (string, string, error) {
		format := materialImageType(filename)
		if format == "" || len(data) == 0 || len(data) > maxMaterialImageBytes {
			return "", "", errMaterialImage
		}
		if valErr := validateMaterialImage(r.Context(), format, data); valErr != nil {
			return "", "", valErr
		}
		material, created, saveErr := s.saveMaterial(r.Context(), projectID, filename, bytes.NewReader(data))
		if saveErr != nil {
			return "", "", saveErr
		}
		if created {
			createdMaterials = append(createdMaterials, material.MaterialID)
		}
		target := "material:" + material.MaterialID
		savedImageTargets = append(savedImageTargets, target)
		return target, "", nil
	})
	if err != nil {
		rollbackMaterials()
		if errors.Is(err, wordread.ErrDocument) {
			writeError(w, http.StatusUnprocessableEntity, "INVALID_WORD_DOCUMENT", "无法解析此 Word 文件，请确认是有效的 .docx 或 .dotx 文档。")
			return
		}
		writeError(w, http.StatusBadRequest, "WORD_EXTRACT_FAILED", "解析 Word 文件失败，请重试。")
		return
	}
	text := strings.TrimSpace(result.Markdown)
	if text == "" {
		rollbackMaterials()
		writeError(w, http.StatusUnprocessableEntity, "EMPTY_DOCUMENT", "Word 文档中未提取到可编辑的文本、公式或图片内容。")
		return
	}
	imageCount := result.ImageCount
	if result.Truncated && (len(createdMaterials) > 0 || len(savedImageTargets) > 0) {
		if len(createdMaterials) > 0 {
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), taskDBLimit)
			for _, id := range createdMaterials {
				if !strings.Contains(text, "material:"+id) {
					_ = s.deleteMaterial(cleanupCtx, projectID, id)
				}
			}
			stop()
		}
		retained := make(map[string]bool)
		for _, target := range savedImageTargets {
			if strings.Contains(text, target) {
				retained[target] = true
			}
		}
		imageCount = len(retained)
	}
	writeJSON(w, http.StatusOK, struct {
		Content      string `json:"content"`
		Truncated    bool   `json:"truncated,omitempty"`
		ImageCount   int    `json:"imageCount,omitempty"`
		FormulaCount int    `json:"formulaCount,omitempty"`
	}{
		Content:      text + "\n",
		Truncated:    result.Truncated,
		ImageCount:   imageCount,
		FormulaCount: result.FormulaCount,
	})
}

func (s *Store) handleDeleteWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	filePath := r.URL.Query().Get("path")
	if !validWorkspacePath(filePath) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "文件路径无效。")
		return
	}
	err := s.deleteWorkspaceFile(r.Context(), r.PathValue("id"), filePath)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "path": filePath})
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "工作区文件不存在。")
	case errors.Is(err, errWorkspaceFileBusy):
		writeError(w, http.StatusConflict, "FILE_BUSY", "该文件正被排队或运行中的任务使用，请先停止任务后再删除。")
	default:
		writeStoreError(w, "delete workspace file", err)
	}
}

func (s *Store) handleWorkspaceText(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if !validWorkspacePath(name) {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", "请输入项目内的相对路径，例如 paper/main.md。")
		return
	}
	file, err := s.workspaceFile(r.Context(), r.PathValue("id"), name)
	s.writeWorkspaceText(w, file, err)
}

func (s *Store) handleWorkspaceVersion(w http.ResponseWriter, r *http.Request) {
	file, err := s.workspaceVersion(r.Context(), r.PathValue("id"), r.PathValue("versionId"))
	s.writeWorkspaceText(w, file, err)
}

func (s *Store) writeWorkspaceText(w http.ResponseWriter, file WorkspaceFile, err error) {
	if err == nil {
		var doc WorkspaceDocument
		doc, err = s.readWorkspaceDocument(file)
		if err == nil {
			writeJSON(w, http.StatusOK, doc)
			return
		}
	}
	writeWorkspaceError(w, "read workspace document", err)
}

func (s *Store) handleSaveWorkspace(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Minute))
	var input struct {
		Path       string  `json:"path"`
		Content    *string `json:"content"`
		BaseSHA256 string  `json:"baseSha256"`
	}
	if !readJSON(w, r, &input, 6*maxWorkspaceText+(8<<10)) {
		return
	}
	if !validWorkspacePath(input.Path) {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", "请输入项目内的相对路径，例如 paper/main.md。")
		return
	}
	if input.Content == nil || len(*input.Content) > maxWorkspaceText || strings.ContainsRune(*input.Content, 0) || !validWorkspaceBase(input.BaseSHA256) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提交 5 MiB 以内的正文和有效的基线摘要。")
		return
	}
	ctx, projectID := r.Context(), r.PathValue("id")
	if _, err := s.getProject(ctx, projectID); err != nil {
		writeWorkspaceError(w, "look up workspace project", err)
		return
	}
	doc, err := s.saveWorkspaceDocument(ctx, projectID, input.Path, strings.ToLower(input.BaseSHA256), *input.Content)
	if err != nil {
		writeWorkspaceError(w, "save workspace document", err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Store) handleRestoreWorkspace(w http.ResponseWriter, r *http.Request) {
	var input struct {
		BaseSHA256 string `json:"baseSha256"`
	}
	if !readJSON(w, r, &input, 4<<10) {
		return
	}
	if input.BaseSHA256 == "" || !validWorkspaceBase(input.BaseSHA256) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "恢复版本时请提供当前文件摘要。")
		return
	}
	doc, err := s.restoreWorkspaceVersion(r.Context(), r.PathValue("id"), r.PathValue("versionId"), strings.ToLower(input.BaseSHA256))
	if err != nil {
		writeWorkspaceError(w, "restore workspace document", err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func writeWorkspaceError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "该项目、文件或版本不存在。")
	case errors.Is(err, errWorkspaceConflict):
		writeError(w, http.StatusConflict, "REVISION_CONFLICT", "文件已有新的版本。请查看最新版后合并改动。")
	case errors.Is(err, errInvalidDiagram):
		writeError(w, http.StatusUnprocessableEntity, "INVALID_DIAGRAM", "请核对流程图名称、节点位置、标签和连线端点。")
	default:
		writeStoreError(w, operation, err)
	}
}
