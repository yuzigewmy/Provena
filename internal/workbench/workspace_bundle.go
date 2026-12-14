package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	workspaceBundleLimit = 24
	workspaceBundleBytes = 32 << 20
	advisorBundlePreset  = "advisor"
	advisorDisclosureMsg = "本审阅包仅包含清单所列固定版本文件及可选结构化核对摘要（不含未勾选历史稿、原始问卷/CSV、运行轨迹或模型凭据）；所选文件本身的正文与图表内容仍须由作者在对外发送前自行审阅。"
)

var (
	markdownImageRefRe = regexp.MustCompile(`!\[[^\]]*\]\(([^)\r\n]+)\)`)
	htmlImageSrcRefRe  = regexp.MustCompile(`(?i)<img\b[^>]*\bsrc=["']([^"'\r\n]+)["']`)
)

type workspaceBundleItem struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type workspaceBundleEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	VersionID  string `json:"versionId,omitempty"`
	MaterialID string `json:"materialId,omitempty"`
	ArtifactID string `json:"artifactId,omitempty"`
	RunID      string `json:"runId,omitempty"`
	StepKey    string `json:"stepKey,omitempty"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	CreatedAt  string `json:"createdAt"`
}

type advisorMainManuscriptRef struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId"`
	SHA256    string `json:"sha256"`
}

type advisorBundleWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Ref     string `json:"ref,omitempty"`
}

type advisorSuggestedItem struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Reason string `json:"reason"`
}

type advisorReviewIssue struct {
	Line               int    `json:"line,omitempty"`
	Category           string `json:"category"`
	Metric             string `json:"metric,omitempty"`
	SelectedValue      string `json:"selectedValue,omitempty"`
	SourceVersionShort string `json:"sourceVersionShort,omitempty"`
	InputVersionShort  string `json:"inputVersionShort,omitempty"`
}

type advisorReviewSummary struct {
	LinkedCount        int                  `json:"linkedCount"`
	ComparedCount      int                  `json:"comparedCount"`
	MismatchedCount    int                  `json:"mismatchedCount"`
	PendingReviewCount int                  `json:"pendingReviewCount"`
	SourceChangedCount int                  `json:"sourceChangedCount"`
	Issues             []advisorReviewIssue `json:"issues"`
}

type advisorBundlePreview struct {
	Files                  []workspaceBundleEntry `json:"files"`
	SuggestedItems         []advisorSuggestedItem `json:"suggestedItems,omitempty"`
	Warnings               []advisorBundleWarning `json:"warnings"`
	TotalBytes             int64                  `json:"totalBytes"`
	RequiresDiscussionMode bool                   `json:"requiresDiscussionMode"`
	Disclosure             string                 `json:"disclosure"`
	ReviewSummary          *advisorReviewSummary  `json:"reviewSummary,omitempty"`
	PreviewHash            string                 `json:"previewHash"`
	mainRef                advisorMainManuscriptRef
}

type workspaceBundleManifest struct {
	ProjectID      string                    `json:"projectId"`
	Preset         string                    `json:"preset,omitempty"`
	DeliveryMode   string                    `json:"deliveryMode,omitempty"`
	MainManuscript *advisorMainManuscriptRef `json:"mainManuscript,omitempty"`
	Disclosure     string                    `json:"disclosure,omitempty"`
	ReviewSummary  *advisorReviewSummary     `json:"reviewSummary,omitempty"`
	Files          []workspaceBundleEntry    `json:"files"`
}

func (s *Store) handleWorkspaceBundlePreview(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Preset               string                `json:"preset"`
		MainVersionID        string                `json:"mainVersionId"`
		Items                []workspaceBundleItem `json:"items"`
		IncludeReviewSummary bool                  `json:"includeReviewSummary"`
	}
	if !readJSON(w, r, &input, 32<<10) {
		return
	}
	if input.Preset != advisorBundlePreset {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "当前仅支持 advisor 导师审阅包预览预设。")
		return
	}
	preview, ok := s.resolveAdvisorBundleOrWriteError(w, r.Context(), r.PathValue("id"), input.MainVersionID, input.Items, input.IncludeReviewSummary)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Store) handleWorkspaceBundle(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Preset               string                `json:"preset"`
		MainVersionID        string                `json:"mainVersionId"`
		IncludeReviewSummary bool                  `json:"includeReviewSummary"`
		PreviewHash          string                `json:"previewHash"`
		DeliveryMode         string                `json:"deliveryMode"`
		VersionIDs           []string              `json:"versionIds"`
		Items                []workspaceBundleItem `json:"items"`
	}
	if !readJSON(w, r, &input, 32<<10) {
		return
	}
	ctx, projectID := r.Context(), r.PathValue("id")

	if input.Preset != "" {
		if input.Preset != advisorBundlePreset || input.VersionIDs != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "导师审阅包预设仅接受 items 清单格式。")
			return
		}
		if strings.TrimSpace(input.PreviewHash) == "" || (input.DeliveryMode != "review" && input.DeliveryMode != "discussion") {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请先生成审阅包预览并选择正式审阅稿（review）或中期讨论稿（discussion）。")
			return
		}
		preview, ok := s.resolveAdvisorBundleOrWriteError(w, ctx, projectID, input.MainVersionID, input.Items, input.IncludeReviewSummary)
		if !ok {
			return
		}
		if preview.PreviewHash != strings.TrimSpace(input.PreviewHash) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":    "PREVIEW_CHANGED",
					"message": "主稿版本状态、复核结论或所选清单已变化，已按原固定版本刷新预览，请核对后再导出。",
				},
				"preview": preview,
			})
			return
		}
		if preview.RequiresDiscussionMode && input.DeliveryMode != "discussion" {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":    "ADVISOR_REVIEW_BLOCKED",
					"message": "当前主稿存在旧版提示、缺失图表或未完成复核的证据项，仅允许显式选择「中期讨论稿（discussion）」导出。",
				},
				"preview": preview,
			})
			return
		}
		mainCopy := preview.mainRef
		manifest := workspaceBundleManifest{
			ProjectID:      projectID,
			Preset:         advisorBundlePreset,
			DeliveryMode:   input.DeliveryMode,
			MainManuscript: &mainCopy,
			Disclosure:     preview.Disclosure,
			ReviewSummary:  preview.ReviewSummary,
			Files:          preview.Files,
		}
		bundle, err := s.packWorkspaceBundle(ctx, manifest)
		if err != nil {
			writeStoreError(w, "pack advisor workspace artifacts", err)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="advisor-review-bundle.zip"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(bundle)))
		_, _ = w.Write(bundle)
		return
	}

	if input.MainVersionID != "" || input.PreviewHash != "" || input.DeliveryMode != "" || input.IncludeReviewSummary {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "使用预设字段时请指定 preset 为 advisor。")
		return
	}
	if input.Items != nil && input.VersionIDs != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请使用一种选项格式提交打包清单。")
		return
	}
	count := len(input.Items) + len(input.VersionIDs)
	if count == 0 || count > workspaceBundleLimit {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择 1 至 24 项原件。")
		return
	}
	for _, id := range input.VersionIDs {
		input.Items = append(input.Items, workspaceBundleItem{Kind: "version", ID: id})
	}
	seen := make(map[workspaceBundleItem]bool, count)
	for _, item := range input.Items {
		if (item.Kind != "version" && item.Kind != "material" && item.Kind != "artifact") || !validRequestID(item.ID) || seen[item] {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择有效且不重复的原件。")
			return
		}
		seen[item] = true
	}

	manifest := workspaceBundleManifest{ProjectID: projectID, Files: make([]workspaceBundleEntry, 0, count)}
	var size int64
	for index, item := range input.Items {
		entry, err := s.workspaceBundleSource(ctx, projectID, item)
		if err != nil {
			writeWorkspaceError(w, "read workspace bundle source", err)
			return
		}
		if entry.Size < 0 {
			writeStoreError(w, "read workspace bundle size", fmt.Errorf("invalid size for %s %s", item.Kind, item.ID))
			return
		}
		if entry.Size > workspaceBundleBytes-size {
			writeError(w, http.StatusRequestEntityTooLarge, "BUNDLE_TOO_LARGE", "选择的原件总大小超过 32 MiB，请移除部分原件后重试。")
			return
		}
		size += entry.Size
		entry.Name = workspaceBundleName(index+1, entry.Path)
		manifest.Files = append(manifest.Files, entry)
	}
	bundle, err := s.packWorkspaceBundle(ctx, manifest)
	if err != nil {
		writeStoreError(w, "pack workspace artifacts", err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="workspace-artifacts.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(bundle)))
	_, _ = w.Write(bundle)
}

func (s *Store) workspaceBundleSource(ctx context.Context, projectID string, item workspaceBundleItem) (workspaceBundleEntry, error) {
	if item.Kind == "artifact" {
		entry := workspaceBundleEntry{Kind: item.Kind, ArtifactID: item.ID}
		var workflow, optionsJSON, markdownText string
		var step int
		err := s.db.QueryRowContext(ctx, `SELECT w.run_id, w.workflow_key, w.options_json, t.workflow_step, t.created_at, length(CAST(t.markdown AS BLOB)), t.markdown
			FROM tasks t JOIN workflow_runs w ON w.run_id = t.workflow_run_id AND w.project_id = t.project_id
			WHERE t.project_id = ? AND t.task_id = ? AND t.status = 'SUCCEEDED'`, projectID, item.ID).
			Scan(&entry.RunID, &workflow, &optionsJSON, &step, &entry.CreatedAt, &entry.Size, &markdownText)
		if err != nil {
			return workspaceBundleEntry{}, err
		}
		stages := workflowStagesForRun(workflow, optionsJSON)
		if step < 0 || step >= len(stages) {
			return workspaceBundleEntry{}, sql.ErrNoRows
		}
		sum := sha256.Sum256([]byte(markdownText))
		entry.SHA256 = hex.EncodeToString(sum[:])
		entry.StepKey = stages[step].key
		entry.Path = workflowArtifactFilename(workflow, stages[step])
		return entry, nil
	}
	if item.Kind == "material" {
		material, err := s.getMaterial(ctx, projectID, item.ID)
		if err != nil {
			return workspaceBundleEntry{}, err
		}
		return workspaceBundleEntry{Kind: item.Kind, Path: material.Name, MaterialID: material.MaterialID,
			SHA256: material.SHA256, Size: material.Size, CreatedAt: material.CreatedAt}, nil
	}
	file, err := s.workspaceVersion(ctx, projectID, item.ID)
	if err != nil {
		return workspaceBundleEntry{}, err
	}
	return workspaceBundleEntry{Kind: item.Kind, Path: file.Path, VersionID: file.VersionID,
		SHA256: file.SHA256, Size: int64(file.Size), CreatedAt: file.CreatedAt}, nil
}

// Numbered entries remain distinct on case-insensitive filesystems and for multiple versions of one path.
func workspaceBundleName(number int, original string) string {
	extension := strings.ToLower(path.Ext(original))
	if len(extension) > 13 || strings.ContainsFunc(strings.TrimPrefix(extension, "."), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) || extension == "." {
		extension = ""
	}
	return fmt.Sprintf("files/%02d%s", number, extension)
}

func (s *Store) packWorkspaceBundle(ctx context.Context, manifest workspaceBundleManifest) ([]byte, error) {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for i := range manifest.Files {
		if err := s.addWorkspaceBundleEntry(ctx, archive, manifest.ProjectID, &manifest.Files[i]); err != nil {
			return nil, err
		}
	}
	entry, err := archive.Create("manifest.json")
	if err != nil {
		return nil, err
	}
	encoder := json.NewEncoder(entry)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(manifest); err != nil {
		return nil, err
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func (s *Store) addWorkspaceBundleEntry(ctx context.Context, archive *zip.Writer, projectID string, file *workspaceBundleEntry) error {
	var source io.Reader
	if file.Kind == "artifact" {
		var text string
		err := s.db.QueryRowContext(ctx, `SELECT markdown FROM tasks
			WHERE project_id = ? AND task_id = ? AND workflow_run_id = ? AND status = 'SUCCEEDED'
			AND length(CAST(markdown AS BLOB)) = ?`, projectID, file.ArtifactID, file.RunID, file.Size).Scan(&text)
		if err != nil {
			return err
		}
		source = strings.NewReader(text)
	} else {
		object, err := s.openObject(file.SHA256)
		if err != nil {
			return err
		}
		defer object.Close()
		source = object
	}
	entry, err := archive.CreateHeader(&zip.FileHeader{Name: file.Name, Method: zip.Store})
	if err != nil {
		return err
	}
	digest := sha256.New()
	written, err := io.Copy(io.MultiWriter(entry, digest), io.LimitReader(contextReader{ctx, source}, file.Size+1))
	if err != nil {
		return err
	}
	actualDigest := hex.EncodeToString(digest.Sum(nil))
	if written != file.Size || (file.Kind != "artifact" && actualDigest != file.SHA256) {
		return fmt.Errorf("invalid content for workspace bundle entry %s", file.Name)
	}
	file.SHA256 = actualDigest
	return nil
}

func shortBundleID(id string) string {
	trimmed := strings.TrimSpace(id)
	if len(trimmed) > 8 {
		return trimmed[:8]
	}
	return trimmed
}

func extractMarkdownImageTargets(markdown string) []string {
	var stripped strings.Builder
	inFence := false
	for _, line := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence {
			stripped.WriteString(line)
			stripped.WriteByte('\n')
		}
	}
	cleanText := stripped.String()
	seen := map[string]bool{}
	var out []string
	addRef := func(raw string) {
		target := strings.TrimSpace(raw)
		if target == "" {
			return
		}
		if strings.HasPrefix(target, "<") && strings.Contains(target, ">") {
			target = strings.TrimSpace(target[1:strings.Index(target, ">")])
		} else if sp := strings.IndexAny(target, " \t"); sp > 0 {
			target = strings.TrimSpace(target[:sp])
		}
		lower := strings.ToLower(target)
		if target == "" || strings.HasPrefix(target, "#") ||
			strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "mailto:") {
			return
		}
		if !seen[target] {
			seen[target] = true
			out = append(out, target)
		}
	}
	for _, m := range markdownImageRefRe.FindAllStringSubmatch(cleanText, -1) {
		if len(m) > 1 {
			addRef(m[1])
		}
	}
	for _, m := range htmlImageSrcRefRe.FindAllStringSubmatch(cleanText, -1) {
		if len(m) > 1 {
			addRef(m[1])
		}
	}
	return out
}

func parsePinnedProjectFigureURL(projectID, rawRef string) (item workspaceBundleItem, foreign bool, matched bool) {
	u, err := url.Parse(rawRef)
	if err != nil {
		return workspaceBundleItem{}, false, false
	}
	p := u.Path
	if !strings.HasPrefix(p, projectsPath+"/") {
		return workspaceBundleItem{}, false, false
	}
	rest := strings.TrimPrefix(p, projectsPath+"/")
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		return workspaceBundleItem{}, false, false
	}
	refProj, err1 := url.PathUnescape(parts[0])
	if err1 != nil || refProj == "" {
		return workspaceBundleItem{}, false, false
	}
	if parts[1] == "materials" && len(parts) >= 3 {
		matID, err2 := url.PathUnescape(parts[2])
		if err2 != nil || !validRequestID(matID) {
			return workspaceBundleItem{}, false, false
		}
		if refProj != projectID {
			return workspaceBundleItem{}, true, true
		}
		return workspaceBundleItem{Kind: "material", ID: matID}, false, true
	}
	if len(parts) >= 4 && parts[1] == "files" && parts[2] == "versions" {
		verID, err2 := url.PathUnescape(parts[3])
		if err2 != nil || !validRequestID(verID) {
			return workspaceBundleItem{}, false, false
		}
		if refProj != projectID {
			return workspaceBundleItem{}, true, true
		}
		return workspaceBundleItem{Kind: "version", ID: verID}, false, true
	}
	return workspaceBundleItem{}, false, false
}

func resolveRelativeWorkspaceFigurePath(mainPath, rawRef string) (string, bool) {
	refPath := rawRef
	if qIdx := strings.IndexAny(refPath, "?#"); qIdx >= 0 {
		refPath = refPath[:qIdx]
	}
	refPath = strings.TrimSpace(strings.ReplaceAll(refPath, "\\", "/"))
	if refPath == "" || strings.HasPrefix(refPath, "/") {
		return "", false
	}
	if unescaped, err := url.PathUnescape(refPath); err == nil {
		refPath = unescaped
	}
	baseDir := path.Dir(mainPath)
	var joined string
	if baseDir == "." || baseDir == "" {
		joined = path.Clean(refPath)
	} else {
		joined = path.Clean(baseDir + "/" + refPath)
	}
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return "", false
	}
	return joined, true
}

func (s *Store) resolveAdvisorBundleOrWriteError(
	w http.ResponseWriter,
	ctx context.Context,
	projectID string,
	mainVersionID string,
	items []workspaceBundleItem,
	includeReviewSummary bool,
) (advisorBundlePreview, bool) {
	if !validRequestID(mainVersionID) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择有效的主稿版本。")
		return advisorBundlePreview{}, false
	}
	count := len(items)
	if count == 0 || count > workspaceBundleLimit {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择 1 至 24 项原件。")
		return advisorBundlePreview{}, false
	}
	seen := make(map[workspaceBundleItem]bool, count)
	mainMatches := 0
	for _, item := range items {
		if (item.Kind != "version" && item.Kind != "material" && item.Kind != "artifact") || !validRequestID(item.ID) || seen[item] {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请选择有效且不重复的原件。")
			return advisorBundlePreview{}, false
		}
		seen[item] = true
		if item.Kind == "version" && item.ID == mainVersionID {
			mainMatches++
		}
	}
	if mainMatches != 1 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "主稿版本必须包含在选定清单中且恰好出现一次。")
		return advisorBundlePreview{}, false
	}

	files := make([]workspaceBundleEntry, 0, count)
	selectedVersionPaths := map[string]bool{}
	var totalSize int64
	var mainEntry workspaceBundleEntry
	for index, item := range items {
		entry, err := s.workspaceBundleSource(ctx, projectID, item)
		if err != nil {
			writeWorkspaceError(w, "read advisor bundle source", err)
			return advisorBundlePreview{}, false
		}
		if entry.Size < 0 {
			writeStoreError(w, "read advisor bundle size", fmt.Errorf("invalid size for %s %s", item.Kind, item.ID))
			return advisorBundlePreview{}, false
		}
		if entry.Size > workspaceBundleBytes-totalSize {
			writeError(w, http.StatusRequestEntityTooLarge, "BUNDLE_TOO_LARGE", "选择的原件总大小超过 32 MiB，请移除部分原件后重试。")
			return advisorBundlePreview{}, false
		}
		totalSize += entry.Size
		entry.Name = workspaceBundleName(index+1, entry.Path)
		files = append(files, entry)
		if entry.Kind == "version" {
			selectedVersionPaths[entry.Path] = true
			if entry.VersionID == mainVersionID {
				mainEntry = entry
			}
		}
	}

	if !markdownPath(mainEntry.Path) {
		writeError(w, http.StatusUnprocessableEntity, "FORMAT_UNSUPPORTED", "导师审阅包主稿须为已保存的 Markdown 稿件。")
		return advisorBundlePreview{}, false
	}
	mainFile, err := s.workspaceVersion(ctx, projectID, mainVersionID)
	if err != nil {
		writeWorkspaceError(w, "read advisor main version", err)
		return advisorBundlePreview{}, false
	}
	mainDoc, err := s.readWorkspaceDocument(mainFile)
	if err != nil {
		writeStoreError(w, "read advisor main content", err)
		return advisorBundlePreview{}, false
	}

	warnings := make([]advisorBundleWarning, 0)
	suggested := make([]advisorSuggestedItem, 0)
	seenSuggested := map[workspaceBundleItem]bool{}
	addSuggested := func(it advisorSuggestedItem) {
		key := workspaceBundleItem{Kind: it.Kind, ID: it.ID}
		if seen[key] || seenSuggested[key] {
			return
		}
		seenSuggested[key] = true
		suggested = append(suggested, it)
	}

	currentMainVerID := mainVersionID
	if curMain, cErr := s.workspaceFile(ctx, projectID, mainFile.Path); cErr == nil && curMain.VersionID != "" {
		currentMainVerID = curMain.VersionID
		if curMain.VersionID != mainVersionID {
			warnings = append(warnings, advisorBundleWarning{
				Code:    "main_outdated",
				Message: fmt.Sprintf("所选主稿（%s）并非该路径的最新已保存版本（%s）。", shortBundleID(mainVersionID), shortBundleID(curMain.VersionID)),
				Ref:     mainFile.Path,
			})
		}
	}

	// Check figure references in main manuscript without guessing same-named attachments or ambiguous multi-version files.
	for _, rawRef := range extractMarkdownImageTargets(mainDoc.Content) {
		if pinnedItem, foreign, isPinned := parsePinnedProjectFigureURL(projectID, rawRef); isPinned {
			if foreign {
				warnings = append(warnings, advisorBundleWarning{
					Code:    "missing_referenced_figure",
					Message: fmt.Sprintf("正文中引用的跨项目图表（%s）不在当前项目范围内。", rawRef),
					Ref:     rawRef,
				})
				continue
			}
			if seen[pinnedItem] {
				continue
			}
			if src, sErr := s.workspaceBundleSource(ctx, projectID, pinnedItem); sErr == nil {
				addSuggested(advisorSuggestedItem{
					Kind:   pinnedItem.Kind,
					ID:     pinnedItem.ID,
					Name:   src.Path,
					Size:   src.Size,
					Reason: "referenced_figure",
				})
			}
			warnings = append(warnings, advisorBundleWarning{
				Code:    "missing_referenced_figure",
				Message: fmt.Sprintf("正文中引用的图表（%s）尚未勾选入审阅包。", rawRef),
				Ref:     rawRef,
			})
			continue
		}

		resolvedPath, validRel := resolveRelativeWorkspaceFigurePath(mainFile.Path, rawRef)
		if !validRel {
			warnings = append(warnings, advisorBundleWarning{
				Code:    "missing_referenced_figure",
				Message: fmt.Sprintf("正文中引用的图表路径（%s）无法解析为项目内唯一文件。", rawRef),
				Ref:     rawRef,
			})
			continue
		}
		if selectedVersionPaths[resolvedPath] {
			continue
		}
		var verCount int
		var onlyVerID string
		var onlySize int64
		_ = s.db.QueryRowContext(ctx, `
			SELECT COUNT(*), COALESCE(MAX(version_id), ''), COALESCE(MAX(size), 0)
			FROM workspace_versions
			WHERE project_id = ? AND path = ?`,
			projectID, resolvedPath,
		).Scan(&verCount, &onlyVerID, &onlySize)
		if verCount == 1 && onlyVerID != "" {
			addSuggested(advisorSuggestedItem{
				Kind:   "version",
				ID:     onlyVerID,
				Name:   resolvedPath,
				Size:   onlySize,
				Reason: "referenced_figure",
			})
			warnings = append(warnings, advisorBundleWarning{
				Code:    "missing_referenced_figure",
				Message: fmt.Sprintf("正文中引用的图表（%s）尚未勾选入审阅包。", resolvedPath),
				Ref:     rawRef,
			})
		} else if verCount > 1 {
			warnings = append(warnings, advisorBundleWarning{
				Code:    "missing_referenced_figure",
				Message: fmt.Sprintf("正文中引用的图表路径（%s）存在多个历史版本，无法自动猜测版本，请人工核对后加入。", resolvedPath),
				Ref:     rawRef,
			})
		} else {
			// verCount == 0: strictly refuse to guess same-named attachments in materials!
			warnings = append(warnings, advisorBundleWarning{
				Code:    "missing_referenced_figure",
				Message: fmt.Sprintf("正文中引用的图表路径（%s）未在工作区找到唯一对应版本（不自动猜测同名附件）。", resolvedPath),
				Ref:     rawRef,
			})
		}
	}

	// Offer uniquely saved comparison reports explicitly linked to mainVersionID (unchecked by default).
	taskRows, tErr := s.db.QueryContext(ctx, `
		SELECT DISTINCT task_id FROM manuscript_comparison_links
		WHERE project_id = ? AND manuscript_version_id = ? ORDER BY ordinal ASC`,
		projectID, mainVersionID,
	)
	var linkedTaskIDs []string
	if tErr == nil {
		for taskRows.Next() {
			var tid string
			if err := taskRows.Scan(&tid); err == nil && tid != "" {
				linkedTaskIDs = append(linkedTaskIDs, tid)
			}
		}
		taskRows.Close()
	}
	for _, tid := range linkedTaskIDs {
		for _, candidatePath := range []string{
			fmt.Sprintf("experiments/%s/comparison-report.md", tid),
			fmt.Sprintf("experiments/%s/remote-comparison.json", tid),
		} {
			var cnt int
			var vid string
			var sz int64
			if err := s.db.QueryRowContext(ctx, `
				SELECT COUNT(*), COALESCE(MAX(version_id), ''), COALESCE(MAX(size), 0)
				FROM workspace_versions WHERE project_id = ? AND path = ?`,
				projectID, candidatePath,
			).Scan(&cnt, &vid, &sz); err == nil && cnt == 1 && vid != "" {
				addSuggested(advisorSuggestedItem{
					Kind:   "version",
					ID:     vid,
					Name:   candidatePath,
					Size:   sz,
					Reason: "linked_comparison_report",
				})
			}
		}
	}

	// Evaluate evidence review state on mainVersionID (uses E2/E3 query).
	evSummary, err := s.evidenceReview(ctx, projectID, mainVersionID, 0)
	if err != nil {
		writeStoreError(w, "evaluate advisor evidence review", err)
		return advisorBundlePreview{}, false
	}
	currentLinks, err := listManuscriptComparisonLinksTx(ctx, s.db, projectID, mainVersionID)
	if err != nil {
		writeStoreError(w, "read advisor comparison links", err)
		return advisorBundlePreview{}, false
	}

	if evSummary.Mismatched > 0 {
		warnings = append(warnings, advisorBundleWarning{
			Code:    "unresolved_evidence_mismatch",
			Message: fmt.Sprintf("主稿存在 %d 处未解决的数据对比不一致项。", evSummary.Mismatched),
		})
	}
	if evSummary.PendingCount > 0 || evSummary.SourceChangedCount > 0 {
		warnings = append(warnings, advisorBundleWarning{
			Code:    "pending_evidence_review",
			Message: fmt.Sprintf("主稿存在 %d 处历史关联待复核、%d 处数据源已更新待确认。", evSummary.PendingCount, evSummary.SourceChangedCount),
		})
	}

	// Build privacy-safe reviewSummary (strictly NO prose quotes, NO raw rows, NO host paths, NO traces/credentials).
	issues := make([]advisorReviewIssue, 0)
	for _, link := range currentLinks {
		eval := evaluateComparisonLink(mainDoc.Content, link)
		if eval.HasNumbers && !eval.Matched {
			issues = append(issues, advisorReviewIssue{
				Line:               eval.Line,
				Category:           "numerical_mismatch",
				Metric:             link.Metric,
				SelectedValue:      link.Value,
				SourceVersionShort: shortBundleID(mainVersionID),
				InputVersionShort:  shortBundleID(link.Input.VersionID),
			})
		}
	}
	for _, it := range evSummary.Items {
		cat := "pending_historical_link"
		if it.SameManuscriptVersion && it.SourceChanged {
			cat = "source_changed"
		}
		issues = append(issues, advisorReviewIssue{
			Line:               it.Line,
			Category:           cat,
			Metric:             it.Metric,
			SelectedValue:      it.Value,
			SourceVersionShort: shortBundleID(it.SourceVersionID),
			InputVersionShort:  shortBundleID(it.InputVersionID),
		})
	}
	canonicalSummary := advisorReviewSummary{
		LinkedCount:        evSummary.Linked,
		ComparedCount:      evSummary.Compared,
		MismatchedCount:    evSummary.Mismatched,
		PendingReviewCount: evSummary.PendingCount,
		SourceChangedCount: evSummary.SourceChangedCount,
		Issues:             issues,
	}

	var exposedSummary *advisorReviewSummary
	if includeReviewSummary {
		copySummary := canonicalSummary
		exposedSummary = &copySummary
	}

	hashInput := struct {
		ProjectID            string                 `json:"projectId"`
		MainVersionID        string                 `json:"mainVersionId"`
		CurrentMainVersionID string                 `json:"currentMainVersionId"`
		IncludeReviewSummary bool                   `json:"includeReviewSummary"`
		Files                []workspaceBundleEntry `json:"files"`
		Warnings             []advisorBundleWarning `json:"warnings"`
		EvidenceState        advisorReviewSummary   `json:"evidenceState"`
	}{
		ProjectID:            projectID,
		MainVersionID:        mainVersionID,
		CurrentMainVersionID: currentMainVerID,
		IncludeReviewSummary: includeReviewSummary,
		Files:                files,
		Warnings:             warnings,
		EvidenceState:        canonicalSummary,
	}
	hashBytes, _ := json.Marshal(hashInput)
	hashSum := sha256.Sum256(hashBytes)

	return advisorBundlePreview{
		Files:                  files,
		SuggestedItems:         suggested,
		Warnings:               warnings,
		TotalBytes:             totalSize,
		RequiresDiscussionMode: len(warnings) > 0,
		Disclosure:             advisorDisclosureMsg,
		ReviewSummary:          exposedSummary,
		PreviewHash:            hex.EncodeToString(hashSum[:]),
		mainRef: advisorMainManuscriptRef{
			Path:      mainEntry.Path,
			VersionID: mainEntry.VersionID,
			SHA256:    mainEntry.SHA256,
		},
	}, true
}
