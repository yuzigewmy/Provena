package workbench

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWorkspaceBundleKeepsSelectedVersions(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	create := func(key string) string {
		t.Helper()
		project, _, err := store.createProject(ctx, createProjectInput{RequestID: key, Title: key, TemplateID: "freeform"})
		if err != nil {
			t.Fatal(err)
		}
		return project.ProjectID
	}
	project, other := create("水位记录"), create("其他项目")
	save := func(projectID, path, base, content string) WorkspaceDocument {
		t.Helper()
		doc, err := store.saveWorkspaceDocument(ctx, projectID, path, base, content)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	old := save(project, "paper/原稿.MD", "", "\ufeff# 初稿\r\n原始读数\r\n")
	latest := save(project, old.Path, old.SHA256, "# 新稿\n复核读数\n")
	foreign := save(other, old.Path, "", "# 其他项目")
	handler := NewHandler(store, nil, HandlerConfig{})
	request := func(input any, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1"+projectsPath+"/"+project+"/files/bundle", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("bundle returned %d, want %d: %s", res.Code, status, res.Body)
		}
		return res
	}
	legacy := func(ids ...string) map[string][]string { return map[string][]string{"versionIds": ids} }
	ids := legacy(latest.VersionID, old.VersionID)
	res := request(ids, http.StatusOK)
	if res.Header().Get("Content-Type") != "application/zip" || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected download headers: %v", res.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 3 {
		t.Fatalf("expected two saved files and a manifest, got %d entries", len(archive.File))
	}
	read := func(name string) []byte {
		t.Helper()
		f, err := archive.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var manifest workspaceBundleManifest
	if err := json.Unmarshal(read("manifest.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ProjectID != project || len(manifest.Files) != 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	for i, doc := range []WorkspaceDocument{latest, old} {
		entry := manifest.Files[i]
		if entry.Name != []string{"files/01.md", "files/02.md"}[i] || entry.VersionID != doc.VersionID ||
			entry.Kind != "version" || entry.Path != doc.Path || entry.SHA256 != doc.SHA256 || entry.Size != int64(doc.Size) || string(read(entry.Name)) != doc.Content {
			t.Fatalf("ZIP did not retain selected version: %+v", entry)
		}
	}
	request(legacy(old.VersionID, old.VersionID), http.StatusBadRequest)
	request(legacy(old.VersionID, foreign.VersionID), http.StatusNotFound)
	request(legacy(make([]string, workspaceBundleLimit+1)...), http.StatusBadRequest)

	saveMaterial := func(projectID, content string) Material {
		t.Helper()
		material, _, err := store.saveMaterial(ctx, projectID, "观测.csv", bytes.NewBufferString(content))
		if err != nil {
			t.Fatal(err)
		}
		return material
	}
	const original = "\ufeffstation,level\r\nA,12\r\n"
	material := saveMaterial(project, original)
	saveMaterial(project, "station,level\nA,14\n")
	foreignMaterial := saveMaterial(other, original)
	originalItem := workspaceBundleItem{Kind: "material", ID: material.MaterialID}
	versionItem := workspaceBundleItem{Kind: "version", ID: old.VersionID}
	mixed := func(items ...workspaceBundleItem) map[string][]workspaceBundleItem {
		return map[string][]workspaceBundleItem{"items": items}
	}
	res = request(mixed(originalItem, versionItem), http.StatusOK)
	archive, err = zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var mixedManifest workspaceBundleManifest
	if err := json.Unmarshal(read("manifest.json"), &mixedManifest); err != nil {
		t.Fatal(err)
	}
	if len(mixedManifest.Files) != 2 || mixedManifest.Files[0] != (workspaceBundleEntry{
		Name: "files/01.csv", Kind: "material", Path: material.Name, MaterialID: material.MaterialID,
		SHA256: material.SHA256, Size: material.Size, CreatedAt: material.CreatedAt,
	}) || mixedManifest.Files[1].VersionID != old.VersionID || string(read("files/01.csv")) != original ||
		string(read("files/02.md")) != old.Content {
		t.Fatalf("mixed ZIP did not retain original order and bytes: %+v", mixedManifest)
	}
	request(mixed(originalItem, originalItem), http.StatusBadRequest)
	request(mixed(originalItem, workspaceBundleItem{Kind: "material", ID: foreignMaterial.MaterialID}), http.StatusNotFound)
	if _, err := store.db.ExecContext(ctx, `UPDATE materials SET size = ? WHERE material_id = ?`, workspaceBundleBytes, material.MaterialID); err != nil {
		t.Fatal(err)
	}
	request(mixed(originalItem, versionItem), http.StatusRequestEntityTooLarge)
	if err := os.WriteFile(store.materialObject(old.SHA256), bytes.Repeat([]byte{'x'}, old.Size), 0600); err != nil {
		t.Fatal(err)
	}
	if failed := request(ids, http.StatusInternalServerError); failed.Header().Get("Content-Type") == "application/zip" {
		t.Fatalf("corrupt source yielded a partial ZIP: %v", failed.Header())
	}
}

func TestAdvisorBundlePinnedManifest(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	store, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	projA, _, err := store.createProject(ctx, createProjectInput{RequestID: "adv-a", Title: "导师审阅项目", TemplateID: "freeform"})
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := store.createProject(ctx, createProjectInput{RequestID: "adv-b", Title: "隔离对比项目", TemplateID: "freeform"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{})

	saveDoc := func(projectID, filePath, baseSha, content string) WorkspaceDocument {
		t.Helper()
		doc, err := store.saveWorkspaceDocument(ctx, projectID, filePath, baseSha, content)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	saveMat := func(projectID, name, content string) Material {
		t.Helper()
		mat, _, err := store.saveMaterial(ctx, projectID, name, bytes.NewBufferString(content))
		if err != nil {
			t.Fatal(err)
		}
		return mat
	}
	callJSON := func(method, route string, payload any, want int) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if payload != nil {
			var mErr error
			body, mErr = json.Marshal(payload)
			if mErr != nil {
				t.Fatal(mErr)
			}
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+route, bytes.NewReader(body))
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d (want %d): %s", method, route, res.Code, want, res.Body.String())
		}
		return res
	}

	// Unselected raw CSV + paired comparison task + unselected raw questionnaire + cross-project same-named image
	csvDoc := saveDoc(projA.ProjectID, "data/visits.csv", "", "baseline,variant\n10,12\n8,11\n12,13\n")
	_ = saveMat(projA.ProjectID, "raw-survey.csv", "respondent,answer\nSYNTH_RAW_SURVEY_SECRET_9912,yes\n")
	// Same-named attachment in project A and project B that MUST NOT be guessed for relative path figures/campus.png
	sameNamedLocalAttachment := saveMat(projA.ProjectID, "campus.png", "PNG_ATTACHMENT_SAME_BASENAME")
	foreignImg := saveMat(projB.ProjectID, "campus.png", "PNG_FOREIGN_PROJECT")

	task, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:       projA.ProjectID,
		RequestID:       "adv-pair",
		Action:          proposeTask,
		Kind:            experimentComparisonTask,
		Instruction:     "配对对比",
		InputVersionIDs: []string{csvDoc.VersionID},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.applyTaskRequest(ctx, taskRequest{
		ProjectID:        projA.ProjectID,
		TaskID:           task.TaskID,
		RequestID:        "adv-confirm",
		Action:           confirmTask,
		ExpectedRevision: task.Revision,
	}, false); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.claimQueuedTask(ctx, projA.ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	compRes, err := store.runExperimentComparison(ctx, projA.ProjectID, claimed.Inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.finishTask(ctx, projA.ProjectID, claimed, taskSucceeded, "", compRes); err != nil {
		t.Fatal(err)
	}

	// Same-named old manuscript (docV1 with linked evidence) and new manuscript (docV2 leaving link unreviewed + referencing figures/campus.png)
	const linkedSentence = "干预后周均停留时长为 12 分钟（SYNTH_PROSE_QUOTE_SECRET_7730）。"
	v1Body := "# 绿地研究初稿\n\n" + linkedSentence + "\n"
	docV1 := saveDoc(projA.ProjectID, "study/main.md", "", v1Body)
	startIdx := strings.Index(v1Body, linkedSentence)
	callJSON(http.MethodPost,
		fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, projA.ProjectID, docV1.VersionID),
		map[string]any{"taskId": task.TaskID, "metric": "variantMean", "startByte": startIdx, "endByte": startIdx + len(linkedSentence)},
		http.StatusCreated)

	v2Body := "# 绿地研究二稿（修订标题）\n\n![实验示意](figures/campus.png)\n\n" + linkedSentence + "\n"
	docV2 := saveDoc(projA.ProjectID, "study/main.md", docV1.SHA256, v2Body)

	previewURL := fmt.Sprintf("%s/%s/files/bundle/preview", projectsPath, projA.ProjectID)
	bundleURL := fmt.Sprintf("%s/%s/files/bundle", projectsPath, projA.ProjectID)

	// Cross-project material ID rejected with 404
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: docV2.VersionID}, {Kind: "material", ID: foreignImg.MaterialID}},
		"includeReviewSummary": true,
	}, http.StatusNotFound)

	// Main manuscript missing from items -> 400
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "material", ID: sameNamedLocalAttachment.MaterialID}},
		"includeReviewSummary": true,
	}, http.StatusBadRequest)

	// Preview docV2 alone: must NOT auto-guess campus.png attachment, must surface missing_referenced_figure + pending_evidence_review
	type previewResp struct {
		Files                  []workspaceBundleEntry `json:"files"`
		Warnings               []struct{ Code, Message, Ref string } `json:"warnings"`
		TotalBytes             int64                  `json:"totalBytes"`
		RequiresDiscussionMode bool                   `json:"requiresDiscussionMode"`
		Disclosure             string                 `json:"disclosure"`
		PreviewHash            string                 `json:"previewHash"`
		ReviewSummary          *struct {
			PendingReviewCount int `json:"pendingReviewCount"`
			Issues             []struct {
				Line               int    `json:"line"`
				Category           string `json:"category"`
				Metric             string `json:"metric"`
				SelectedValue      string `json:"selectedValue"`
				SourceVersionShort string `json:"sourceVersionShort"`
			} `json:"issues"`
		} `json:"reviewSummary"`
	}
	var pv previewResp
	if err := json.Unmarshal(callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: docV2.VersionID}},
		"includeReviewSummary": true,
	}, http.StatusOK).Body.Bytes(), &pv); err != nil {
		t.Fatal(err)
	}
	if len(pv.Files) != 1 || pv.Files[0].VersionID != docV2.VersionID || !pv.RequiresDiscussionMode || pv.PreviewHash == "" {
		t.Fatalf("unexpected advisor preview: %+v", pv)
	}
	warnCodes := map[string]bool{}
	for _, w := range pv.Warnings {
		warnCodes[w.Code] = true
	}
	if !warnCodes["missing_referenced_figure"] || !warnCodes["pending_evidence_review"] {
		t.Fatalf("expected missing_referenced_figure and pending_evidence_review warnings, got %+v", pv.Warnings)
	}

	// Exporting in "review" mode when warnings exist MUST be blocked (409)!
	callJSON(http.MethodPost, bundleURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: docV2.VersionID}},
		"includeReviewSummary": true,
		"previewHash":          pv.PreviewHash,
		"deliveryMode":         "review",
	}, http.StatusConflict)

	// Save a newer docV3 AFTER preview -> submitting stale previewHash MUST return 409 PREVIEW_CHANGED without swapping docV2 to docV3!
	docV3 := saveDoc(projA.ProjectID, "study/main.md", docV2.SHA256, "# 绿地研究三稿\n\n" + linkedSentence + "\n")
	staleRes := callJSON(http.MethodPost, bundleURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: docV2.VersionID}},
		"includeReviewSummary": true,
		"previewHash":          pv.PreviewHash,
		"deliveryMode":         "discussion",
	}, http.StatusConflict)
	var staleBody struct {
		Error   struct{ Code string } `json:"error"`
		Preview previewResp           `json:"preview"`
	}
	if err := json.Unmarshal(staleRes.Body.Bytes(), &staleBody); err != nil {
		t.Fatal(err)
	}
	if staleBody.Error.Code != "PREVIEW_CHANGED" || len(staleBody.Preview.Files) != 1 || staleBody.Preview.Files[0].VersionID != docV2.VersionID {
		t.Fatalf("expected 409 PREVIEW_CHANGED preserving pinned docV2 (%s, not docV3 %s), got %+v", docV2.VersionID, docV3.VersionID, staleBody)
	}

	// Confirm export with refreshed previewHash in explicit "discussion" mode -> packs pinned docV2!
	zipRes := callJSON(http.MethodPost, bundleURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        docV2.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: docV2.VersionID}},
		"includeReviewSummary": true,
		"previewHash":          staleBody.Preview.PreviewHash,
		"deliveryMode":         "discussion",
	}, http.StatusOK)

	zr, err := zip.NewReader(bytes.NewReader(zipRes.Body.Bytes()), int64(zipRes.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	zipEntries := map[string][]byte{}
	for _, zf := range zr.File {
		rc, oErr := zf.Open()
		if oErr != nil {
			t.Fatal(oErr)
		}
		data, rErr := io.ReadAll(rc)
		_ = rc.Close()
		if rErr != nil {
			t.Fatal(rErr)
		}
		zipEntries[zf.Name] = data
	}
	if len(zipEntries) != 2 || string(zipEntries["files/01.md"]) != docV2.Content {
		t.Fatalf("expected pinned docV2 content and manifest.json only, got %d entries", len(zipEntries))
	}
	sum01 := sha256.Sum256(zipEntries["files/01.md"])
	if hex.EncodeToString(sum01[:]) != docV2.SHA256 {
		t.Fatalf("SHA-256 mismatch on files/01.md")
	}
	manifestRaw := string(zipEntries["manifest.json"])
	if strings.Contains(manifestRaw, "SYNTH_PROSE_QUOTE_SECRET_7730") ||
		strings.Contains(manifestRaw, "SYNTH_RAW_SURVEY_SECRET_9912") ||
		strings.Contains(manifestRaw, dataDir) {
		t.Fatalf("manifest.json leaked prose quote, unselected survey marker, or host temp dir: %s", manifestRaw)
	}
	for name, content := range zipEntries {
		if strings.Contains(string(content), "SYNTH_RAW_SURVEY_SECRET_9912") {
			t.Fatalf("ZIP entry %s leaked unselected raw survey data", name)
		}
	}
}

func TestAdvisorBundleDisclosure(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	proj, _, err := store.createProject(ctx, createProjectInput{RequestID: "adv-disc", Title: "导师包边界与披露", TemplateID: "freeform"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, HandlerConfig{})
	callJSON := func(method, route string, payload any, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+route, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d (want %d): %s", method, route, res.Code, want, res.Body.String())
		}
		return res
	}
	saveDoc := func(filePath, baseSha, content string) WorkspaceDocument {
		t.Helper()
		doc, err := store.saveWorkspaceDocument(ctx, proj.ProjectID, filePath, baseSha, content)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}

	// Clean manuscript + out-of-order same-named appendix versions + includeReviewSummary: false -> "review" mode succeeds!
	figDoc := saveDoc("figures/plot.svg", "", "<svg></svg>")
	mainClean := saveDoc("paper/clean.md", "", "# 定稿\n\n![结果图](../figures/plot.svg)\n")
	appV1 := saveDoc("paper/appendix.md", "", "# 附录初版\n")
	appV2 := saveDoc("paper/appendix.md", appV1.SHA256, "# 附录二版\n")

	previewURL := fmt.Sprintf("%s/%s/files/bundle/preview", projectsPath, proj.ProjectID)
	bundleURL := fmt.Sprintf("%s/%s/files/bundle", projectsPath, proj.ProjectID)

	orderedItems := []workspaceBundleItem{
		{Kind: "version", ID: appV2.VersionID},
		{Kind: "version", ID: mainClean.VersionID},
		{Kind: "version", ID: figDoc.VersionID},
		{Kind: "version", ID: appV1.VersionID},
	}
	var cleanPreview struct {
		RequiresDiscussionMode bool   `json:"requiresDiscussionMode"`
		PreviewHash            string `json:"previewHash"`
		Disclosure             string `json:"disclosure"`
		ReviewSummary          any    `json:"reviewSummary"`
	}
	if err := json.Unmarshal(callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                orderedItems,
		"includeReviewSummary": false,
	}, http.StatusOK).Body.Bytes(), &cleanPreview); err != nil {
		t.Fatal(err)
	}
	if cleanPreview.RequiresDiscussionMode || cleanPreview.ReviewSummary != nil || cleanPreview.Disclosure == "" {
		t.Fatalf("expected clean review-ready preview without reviewSummary, got %+v", cleanPreview)
	}

	zipRes := callJSON(http.MethodPost, bundleURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                orderedItems,
		"includeReviewSummary": false,
		"previewHash":          cleanPreview.PreviewHash,
		"deliveryMode":         "review",
	}, http.StatusOK)
	zr, err := zip.NewReader(bytes.NewReader(zipRes.Body.Bytes()), int64(zipRes.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 5 {
		t.Fatalf("expected 4 files + manifest.json, got %d", len(zr.File))
	}
	var manifestMap map[string]any
	for _, zf := range zr.File {
		if zf.Name == "manifest.json" {
			rc, _ := zf.Open()
			raw, _ := io.ReadAll(rc)
			_ = rc.Close()
			if err := json.Unmarshal(raw, &manifestMap); err != nil {
				t.Fatal(err)
			}
		}
	}
	if manifestMap["preset"] != "advisor" || manifestMap["deliveryMode"] != "review" || manifestMap["reviewSummary"] != nil {
		t.Fatalf("unexpected clean advisor manifest: %+v", manifestMap)
	}

	// Boundary: 24 items allowed, 25 items rejected (400)
	items24 := []workspaceBundleItem{{Kind: "version", ID: mainClean.VersionID}}
	for i := 0; i < 23; i++ {
		d := saveDoc(fmt.Sprintf("notes/item-%02d.md", i), "", fmt.Sprintf("note %d", i))
		items24 = append(items24, workspaceBundleItem{Kind: "version", ID: d.VersionID})
	}
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                items24,
		"includeReviewSummary": false,
	}, http.StatusOK)
	extra25 := saveDoc("notes/item-24.md", "", "note 24")
	items25 := append(append([]workspaceBundleItem{}, items24...), workspaceBundleItem{Kind: "version", ID: extra25.VersionID})
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                items25,
		"includeReviewSummary": false,
	}, http.StatusBadRequest)

	// Boundary: exact 32 MiB passes preview size limit, 32 MiB + 1 byte returns 413 BUNDLE_TOO_LARGE
	mat, _, err := store.saveMaterial(ctx, proj.ProjectID, "big.bin", bytes.NewBufferString("x"))
	if err != nil {
		t.Fatal(err)
	}
	exactRemaining := int64(workspaceBundleBytes) - int64(mainClean.Size)
	if _, err := store.db.ExecContext(ctx, `UPDATE materials SET size = ? WHERE material_id = ?`, exactRemaining, mat.MaterialID); err != nil {
		t.Fatal(err)
	}
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: mainClean.VersionID}, {Kind: "material", ID: mat.MaterialID}},
		"includeReviewSummary": false,
	}, http.StatusOK)
	if _, err := store.db.ExecContext(ctx, `UPDATE materials SET size = ? WHERE material_id = ?`, exactRemaining+1, mat.MaterialID); err != nil {
		t.Fatal(err)
	}
	callJSON(http.MethodPost, previewURL, map[string]any{
		"preset":               "advisor",
		"mainVersionId":        mainClean.VersionID,
		"items":                []workspaceBundleItem{{Kind: "version", ID: mainClean.VersionID}, {Kind: "material", ID: mat.MaterialID}},
		"includeReviewSummary": false,
	}, http.StatusRequestEntityTooLarge)
}
