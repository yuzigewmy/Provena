package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResearchExampleLocalJourney(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()

	// Pure local handler: zero model client, zero ExecutorBridge credentials.
	handler := NewHandler(store, nil, HandlerConfig{})
	send := func(method, route string, body any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			var mErr error
			raw, mErr = json.Marshal(body)
			if mErr != nil {
				t.Fatalf("json.Marshal: %v", mErr)
			}
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1"+route, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s %s: got %d want %d: %s", method, route, rec.Code, wantStatus, rec.Body.String())
		}
		return rec
	}

	// 1. Create example project (and verify idempotent replay with identical requestId).
	createPayload := map[string]any{
		"requestId":  "example-campus-green-1",
		"title":      "示例 · 校园绿地",
		"goal":       "体验纯本机配对统计、句子证据绑定与数字不一致检查（无需连接模型）",
		"templateId": "paper",
	}
	createRes := send(http.MethodPost, projectsPath, createPayload, http.StatusCreated)
	var proj Project
	if err := json.Unmarshal(createRes.Body.Bytes(), &proj); err != nil {
		t.Fatalf("decode project: %v", err)
	}
	replayRes := send(http.MethodPost, projectsPath, createPayload, http.StatusOK)
	var replayProj Project
	if err := json.Unmarshal(replayRes.Body.Bytes(), &replayProj); err != nil || replayProj.ProjectID != proj.ProjectID {
		t.Fatalf("expected idempotent project replay, got %+v (%v)", replayProj, err)
	}

	// 2. Save 3-row paired CSV (variant values 12, 11, 13 -> variantMean = 12) and manuscript with intentional error (15) on line 5.
	csvContent := "baseline,variant\n10,12\n8,11\n12,13\n"
	csvRes := send(http.MethodPut, fmt.Sprintf("%s/%s/files/text", projectsPath, proj.ProjectID), map[string]any{
		"path":    "data/visits.csv",
		"content": csvContent,
	}, http.StatusOK)
	var csvDoc WorkspaceDocument
	if err := json.Unmarshal(csvRes.Body.Bytes(), &csvDoc); err != nil {
		t.Fatalf("decode csvDoc: %v", err)
	}

	manuscriptLines := []string{
		"# 校园口袋绿地改造对停留时长的影响",
		"",
		"## 1. 数据与样本",
		"本研究采集了改造前后的日均停留时长配对样本（n = 3）。",
		"实验组日均停留 15 分钟。",
	}
	manuscriptContent := strings.Join(manuscriptLines, "\n") + "\n"
	mdRes := send(http.MethodPut, fmt.Sprintf("%s/%s/files/text", projectsPath, proj.ProjectID), map[string]any{
		"path":    "paper/main.md",
		"content": manuscriptContent,
	}, http.StatusOK)
	var mdDoc WorkspaceDocument
	if err := json.Unmarshal(mdRes.Body.Bytes(), &mdDoc); err != nil {
		t.Fatalf("decode mdDoc: %v", err)
	}

	// 3. Propose paired comparison task pinned to csvDoc.VersionID, then confirm to run local computation.
	tasksRoute := fmt.Sprintf("%s/%s/tasks", projectsPath, proj.ProjectID)
	propRes := send(http.MethodPost, tasksRoute, map[string]any{
		"requestId":       "example-propose-cmp",
		"kind":            "experiment-comparison",
		"instruction":     "核对校园绿地改造前后日均停留时长均值",
		"inputVersionIds": []string{csvDoc.VersionID},
	}, http.StatusCreated)
	var proposed Task
	if err := json.Unmarshal(propRes.Body.Bytes(), &proposed); err != nil {
		t.Fatalf("decode proposed task: %v", err)
	}
	if len(proposed.Inputs) != 1 || proposed.Inputs[0].VersionID != csvDoc.VersionID {
		t.Fatalf("proposed task must pin csv version %s, got %+v", csvDoc.VersionID, proposed.Inputs)
	}

	send(http.MethodPost, fmt.Sprintf("%s/%s/confirm", tasksRoute, proposed.TaskID), map[string]any{
		"requestId":        "example-confirm-cmp",
		"expectedRevision": proposed.Revision,
	}, http.StatusAccepted)

	var completed Task
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		taskRes := send(http.MethodGet, fmt.Sprintf("%s/%s", tasksRoute, proposed.TaskID), nil, http.StatusOK)
		_ = json.Unmarshal(taskRes.Body.Bytes(), &completed)
		if completed.Status == taskSucceeded || completed.Status == taskFailed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if completed.Status != taskSucceeded {
		t.Fatalf("expected paired comparison to succeed locally, got status=%s msg=%s", completed.Status, completed.Message)
	}

	evRes := send(http.MethodGet, fmt.Sprintf("%s/%s/artifact", tasksRoute, proposed.TaskID), nil, http.StatusOK)
	var report struct {
		Metrics struct {
			VariantMean json.Number `json:"variantMean"`
		} `json:"metrics"`
	}
	dec := json.NewDecoder(bytes.NewReader(evRes.Body.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&report); err != nil {
		t.Fatalf("decode evidence report: %v", err)
	}
	if report.Metrics.VariantMean.String() != "12" {
		t.Fatalf("expected variantMean = 12, got %q", report.Metrics.VariantMean.String())
	}

	// 4. Link line 5 ("实验组日均停留 15 分钟。") to variantMean (12) and run detailed check.
	line5 := "实验组日均停留 15 分钟。"
	startByte := strings.Index(manuscriptContent, line5)
	if startByte < 0 {
		t.Fatalf("line 5 not found in manuscript")
	}
	send(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/comparison-links", projectsPath, proj.ProjectID, mdDoc.VersionID), map[string]any{
		"taskId":    proposed.TaskID,
		"metric":    "variantMean",
		"startByte": startByte,
		"endByte":   startByte + len(line5),
	}, http.StatusCreated)

	checkRes := send(http.MethodPost, fmt.Sprintf("%s/%s/files/versions/%s/check", projectsPath, proj.ProjectID, mdDoc.VersionID), map[string]any{
		"stage": "draft",
	}, http.StatusOK)
	var checkOut struct {
		Diagnostics []struct {
			Rule     string `json:"rule"`
			Severity string `json:"severity"`
			Line     int    `json:"line"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(checkRes.Body.Bytes(), &checkOut); err != nil {
		t.Fatalf("decode paper check: %v", err)
	}
	foundLine5 := false
	for _, iss := range checkOut.Diagnostics {
		if iss.Line == 5 && strings.Contains(iss.Message, "12") {
			foundLine5 = true
			break
		}
	}
	if !foundLine5 {
		t.Fatalf("expected manuscript check to catch 15 vs 12 mismatch on line 5, got diagnostics=%+v", checkOut.Diagnostics)
	}

	// 5. Verify 0 model calls were made throughout the entire journey.
	finalProj, err := store.getProject(ctx, proj.ProjectID)
	if err != nil {
		t.Fatalf("getProject: %v", err)
	}
	if finalProj.ModelRunsUsed != 0 {
		t.Fatalf("expected 0 model runs used, got %d", finalProj.ModelRunsUsed)
	}
}
