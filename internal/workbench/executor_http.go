package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
	"research-agent/internal/runtimepkg"
	"research-agent/internal/wordexport"
)

func registerExecutorAPI(mux *http.ServeMux, store *Store, bridge *ExecutorBridge) {
	if bridge == nil {
		return
	}

	// Internal loopback-only proxy & peer-critic MCP bridge (§3.7, Appendix A).
	if bridge.Proxy != nil {
		mux.Handle(executor.LLMProxyPathPrefix, bridge.Proxy)
	}
	if bridge.PeerMCP != nil {
		mux.Handle(executor.PeerMCPPathPrefix, bridge.PeerMCP)
	}

	// 1. GET /api/v1/executor/status
	mux.HandleFunc("GET /api/v1/executor/status", func(w http.ResponseWriter, r *http.Request) {
		report := bridge.Locator.InspectAll(r.Context())
		hostStatus := sanitizeHostDBStatus(bridge.CCSwitch.HostStatus(r.Context()))
		projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
		routes, err := store.listEffectiveRoutes(r.Context(), projectID)
		if err != nil {
			writeStoreError(w, "list executor routing", err)
			return
		}
		profiles, err := bridge.CCSwitch.ListProfiles(r.Context())
		if err != nil {
			writeStoreError(w, "list cc-switch profiles", err)
			return
		}
		configuredCount := 0
		dispatchableCount := 0
		profileReadiness := make(map[string]roleReadiness, len(profiles))
		for _, p := range profiles {
			if p.Configured {
				configuredCount++
			}
			eval := bridge.evaluateProfileReadiness(p)
			if eval.Dispatchable {
				dispatchableCount++
			}
			profileReadiness[p.AppType+":"+p.ID] = eval
		}
		roleReadinessMap := make(map[executor.Role]roleReadiness, len(routes))
		for _, rt := range routes {
			rr := bridge.roleReadiness(r.Context(), projectID, rt.Role)
			rr.AppType = ""
			rr.ProfileID = ""
			roleReadinessMap[rt.Role] = rr
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, struct {
			Runtime              runtimepkg.Report               `json:"runtime"`
			CCSwitch             ccswitch.HostDBStatus           `json:"ccswitch"`
			ConfiguredProfiles   int                             `json:"configuredProfiles"`
			DispatchableProfiles int                             `json:"dispatchableProfiles"`
			TotalProfiles        int                             `json:"totalProfiles"`
			Routes               []ccswitch.RoleRoute            `json:"routes"`
			RoleReadiness        map[executor.Role]roleReadiness `json:"roleReadiness"`
			ProfileReadiness     map[string]roleReadiness        `json:"profileReadiness"`
		}{
			Runtime:              report,
			CCSwitch:             hostStatus,
			ConfiguredProfiles:   configuredCount,
			DispatchableProfiles: dispatchableCount,
			TotalProfiles:        len(profiles),
			Routes:               routes,
			RoleReadiness:        roleReadinessMap,
			ProfileReadiness:     profileReadiness,
		})
	})
	mux.HandleFunc("/api/v1/executor/status", methodNotAllowed("GET, HEAD"))

	// 2. GET / POST /api/v1/ccswitch/profiles & DELETE /api/v1/ccswitch/profiles/{appType}/{profileId}
	mux.HandleFunc("GET /api/v1/ccswitch/profiles", func(w http.ResponseWriter, r *http.Request) {
		profiles, err := bridge.CCSwitch.ListProfiles(r.Context())
		if err != nil {
			writeStoreError(w, "list ccswitch profiles", err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, struct {
			HostStatus ccswitch.HostDBStatus `json:"hostStatus"`
			Profiles   []ccswitch.Profile    `json:"profiles"`
		}{
			HostStatus: sanitizeHostDBStatus(bridge.CCSwitch.HostStatus(r.Context())),
			Profiles:   profiles,
		})
	})

	mux.HandleFunc("POST /api/v1/ccswitch/profiles", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Action     string                      `json:"action"` // "upsert" (default) | "import_host" | "set_shared_host" | "probe"
			SharedMode *bool                       `json:"sharedMode,omitempty"`
			Profile    *ccswitch.UpsertProfileInput `json:"profile,omitempty"`
			ProfileID  string                      `json:"profileId,omitempty"`
			AppType    string                      `json:"appType,omitempty"`
		}
		if !readJSON(w, r, &body, 32<<10) {
			return
		}
		action := strings.ToLower(strings.TrimSpace(body.Action))
		if action == "" {
			action = "upsert"
		}
		switch action {
		case "import_host":
			count, err := bridge.CCSwitch.ImportFromHostDB(r.Context())
			if err != nil {
				writeError(w, http.StatusBadRequest, "CCSWITCH_IMPORT_FAILED", err.Error())
				return
			}
			profiles, _ := bridge.CCSwitch.ListProfiles(r.Context())
			writeJSON(w, http.StatusOK, map[string]any{
				"imported":   count,
				"hostStatus": sanitizeHostDBStatus(bridge.CCSwitch.HostStatus(r.Context())),
				"profiles":   profiles,
			})
		case "set_shared_host":
			enabled := body.SharedMode != nil && *body.SharedMode
			if err := bridge.CCSwitch.SetSharedHostMode(r.Context(), enabled); err != nil {
				writeError(w, http.StatusBadRequest, "CCSWITCH_SHARED_FAILED", err.Error())
				return
			}
			profiles, _ := bridge.CCSwitch.ListProfiles(r.Context())
			writeJSON(w, http.StatusOK, map[string]any{
				"hostStatus": sanitizeHostDBStatus(bridge.CCSwitch.HostStatus(r.Context())),
				"profiles":   profiles,
			})
		case "probe":
			resolved, err := bridge.CCSwitch.ResolveProfile(r.Context(), body.ProfileID, body.AppType)
			if err != nil {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到目标供应商档案。")
				return
			}
			result := ccswitch.ProbeProfile(r.Context(), resolved)
			writeJSON(w, http.StatusOK, result)
		case "upsert":
			if body.Profile == nil {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "缺少 profile 配置对象。")
				return
			}
			saved, err := bridge.CCSwitch.UpsertProfile(r.Context(), *body.Profile)
			if err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
				return
			}
			profiles, _ := bridge.CCSwitch.ListProfiles(r.Context())
			writeJSON(w, http.StatusOK, map[string]any{
				"profile":  saved,
				"profiles": profiles,
			})
		default:
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "不支持的 CC-Switch 操作类型。")
		}
	})
	mux.HandleFunc("/api/v1/ccswitch/profiles", methodNotAllowed("GET, HEAD, POST"))

	mux.HandleFunc("DELETE /api/v1/ccswitch/profiles/{appType}/{profileId}", func(w http.ResponseWriter, r *http.Request) {
		err := bridge.CCSwitch.DeleteProfile(r.Context(), r.PathValue("appType"), r.PathValue("profileId"))
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "供应商档案不存在。")
			return
		}
		if err != nil {
			writeStoreError(w, "delete ccswitch profile", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	})

	// 3. POST /api/v1/ccswitch/activate-isolated (strictly writes inside .provena/homes/{claude,codex})
	mux.HandleFunc("POST /api/v1/ccswitch/activate-isolated", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			AppType   string `json:"appType"`
			ProfileID string `json:"profileId"`
		}
		if !readJSON(w, r, &input, 4<<10) {
			return
		}
		if err := bridge.CCSwitch.ActivateIsolatedDefault(r.Context(), input.AppType, input.ProfileID); err != nil {
			writeError(w, http.StatusBadRequest, "ACTIVATE_ISOLATED_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "已写入 .provena/homes/ 独立隔离默认配置（绝不修改宿主机 ~/.claude、~/.codex、~/.cc-switch）。",
		})
	})
	mux.HandleFunc("/api/v1/ccswitch/activate-isolated", methodNotAllowed("POST"))

	// Legacy activate-host route is explicitly blocked to protect host CLI configs.
	mux.HandleFunc("POST /api/v1/ccswitch/activate-host", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "HOST_ISOLATION_ENFORCED", ccswitch.ErrHostIsolationEnforced.Error())
	})
	mux.HandleFunc("/api/v1/ccswitch/activate-host", methodNotAllowed("POST"))

	// 4. GET / PUT /api/v1/executor/routing
	mux.HandleFunc("GET /api/v1/executor/routing", func(w http.ResponseWriter, r *http.Request) {
		projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
		effective, err := store.listEffectiveRoutes(r.Context(), projectID)
		if err != nil {
			writeStoreError(w, "read effective routes", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"routes": effective})
	})
	mux.HandleFunc("PUT /api/v1/executor/routing", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Scope  string               `json:"scope"` // "global" or projectId
			Routes []ccswitch.RoleRoute `json:"routes"`
		}
		if !readJSON(w, r, &input, 32<<10) {
			return
		}
		if len(input.Routes) == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提供至少一条角色路由配置。")
			return
		}
		if err := store.upsertRoleRoutes(r.Context(), input.Scope, input.Routes); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		projectID := ""
		if input.Scope != "" && input.Scope != "global" {
			projectID = input.Scope
		}
		effective, err := store.listEffectiveRoutes(r.Context(), projectID)
		if err != nil {
			writeStoreError(w, "read effective routes", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"routes": effective})
	})
	mux.HandleFunc("/api/v1/executor/routing", methodNotAllowed("GET, HEAD, PUT"))

	// 5. GET /api/v1/projects/{id}/tasks/{taskId}/trace (JSON or SSE stream)
	mux.HandleFunc("GET "+projectsPath+"/{id}/tasks/{taskId}/trace", func(w http.ResponseWriter, r *http.Request) {
		projectID := r.PathValue("id")
		taskID := r.PathValue("taskId")
		wantsSSE := r.URL.Query().Get("stream") == "1" || strings.Contains(r.Header.Get("Accept"), "text/event-stream")
		if wantsSSE {
			flusher, ok := w.(http.Flusher)
			if !ok {
				writeError(w, http.StatusInternalServerError, "SSE_UNSUPPORTED", "当前响应不支持流式推送。")
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			backlog, ch, unsub := bridge.Traces.Subscribe(projectID, taskID)
			defer unsub()
			for _, ev := range backlog {
				writeTraceSSEEvent(w, flusher, ev)
			}
			heartbeat := time.NewTicker(15 * time.Second)
			defer heartbeat.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case ev := <-ch:
					writeTraceSSEEvent(w, flusher, ev)
				case <-heartbeat.C:
					_, _ = w.Write([]byte(": ping\n\n"))
					flusher.Flush()
				}
			}
		}

		// JSON snapshot: prefer persisted executor_runs, merge live memory backlog if running.
		rec, err := store.loadTaskExecutorTrace(r.Context(), projectID, taskID)
		if errors.Is(err, sql.ErrNoRows) {
			backlog, _, unsub := bridge.Traces.Subscribe(projectID, taskID)
			unsub()
			writeJSON(w, http.StatusOK, map[string]any{
				"taskId": taskID,
				"events": backlog,
			})
			return
		}
		if err != nil {
			writeStoreError(w, "read task trace", err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})

	// 6. GET /api/v1/projects/{id}/executor-runs
	mux.HandleFunc("GET "+projectsPath+"/{id}/executor-runs", func(w http.ResponseWriter, r *http.Request) {
		limit := 30
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		runs, err := store.listExecutorRuns(r.Context(), r.PathValue("id"), limit)
		if err != nil {
			writeStoreError(w, "list executor runs", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": runs})
	})

	// 7. GET/PUT /api/v1/projects/{id}/blackboard
	mux.HandleFunc("GET "+projectsPath+"/{id}/blackboard", func(w http.ResponseWriter, r *http.Request) {
		bb, _, sha, err := store.loadProjectBlackboard(r.Context(), r.PathValue("id"))
		if err != nil {
			writeStoreError(w, "load blackboard", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sha256": sha, "blackboard": bb})
	})
	mux.HandleFunc("PUT "+projectsPath+"/{id}/blackboard", func(w http.ResponseWriter, r *http.Request) {
		var bb ManuscriptBlackboard
		if !readJSON(w, r, &bb, 256<<10) {
			return
		}
		doc, err := store.saveProjectBlackboard(r.Context(), r.PathValue("id"), bb)
		if err != nil {
			writeStoreError(w, "save blackboard", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sha256": doc.SHA256, "versionId": doc.VersionID, "blackboard": bb})
	})

	// 8. GET /api/v1/projects/{id}/revision-tickets
	mux.HandleFunc("GET "+projectsPath+"/{id}/revision-tickets", func(w http.ResponseWriter, r *http.Request) {
		tickets, err := store.listRevisionTickets(r.Context(), r.PathValue("id"), r.URL.Query().Get("reviewRunId"))
		if err != nil {
			writeStoreError(w, "list revision tickets", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": tickets})
	})

	// 9. GET/PATCH /api/v1/projects/{id}/hitl-mode
	mux.HandleFunc("GET "+projectsPath+"/{id}/hitl-mode", func(w http.ResponseWriter, r *http.Request) {
		projectID := r.PathValue("id")
		if _, err := store.getProject(r.Context(), projectID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
				return
			}
			writeStoreError(w, "read hitl mode", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"hitlMode": store.getProjectHITLMode(r.Context(), projectID)})
	})
	mux.HandleFunc("PATCH "+projectsPath+"/{id}/hitl-mode", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			HITLMode string `json:"hitlMode"`
		}
		if !readJSON(w, r, &input, 2<<10) {
			return
		}
		mode, err := store.setProjectHITLMode(r.Context(), r.PathValue("id"), input.HITLMode)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"hitlMode": mode})
	})

	// 10. POST /api/v1/projects/{id}/export/docx-diff (pure-Go OOXML Track Changes .docx)
	mux.HandleFunc("POST "+projectsPath+"/{id}/export/docx-diff", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			OldVersionID string `json:"oldVersionId"`
			NewVersionID string `json:"newVersionId"`
			ReviewRunID  string `json:"reviewRunId,omitempty"`
			Title        string `json:"title,omitempty"`
			Author       string `json:"author,omitempty"`
		}
		if !readJSON(w, r, &input, 8<<10) {
			return
		}
		projectID := r.PathValue("id")
		oldFile, err := store.workspaceVersion(r.Context(), projectID, strings.TrimSpace(input.OldVersionID))
		if err != nil {
			writeWorkspaceError(w, "read old version for docx diff", err)
			return
		}
		newFile, err := store.workspaceVersion(r.Context(), projectID, strings.TrimSpace(input.NewVersionID))
		if err != nil {
			writeWorkspaceError(w, "read new version for docx diff", err)
			return
		}
		oldDoc, err := store.readWorkspaceDocument(oldFile)
		if err != nil {
			writeStoreError(w, "read old markdown content", err)
			return
		}
		newDoc, err := store.readWorkspaceDocument(newFile)
		if err != nil {
			writeStoreError(w, "read new markdown content", err)
			return
		}

		var comments []wordexport.DiffComment
		if tickets, tErr := store.listRevisionTickets(r.Context(), projectID, input.ReviewRunID); tErr == nil {
			for _, tk := range tickets {
				comments = append(comments, wordexport.DiffComment{
					Line:     tk.LineStart,
					Category: tk.Category,
					Author:   "Provena Blind Review",
					Text:     tk.Finding + " → " + tk.Suggestion,
				})
			}
		}

		docxBytes, err := wordexport.ExportTrackChangesDOCX(oldDoc.Content, newDoc.Content, wordexport.DiffDocxOptions{
			Title:    input.Title,
			Author:   input.Author,
			OldLabel: oldFile.VersionID[:min(8, len(oldFile.VersionID))],
			NewLabel: newFile.VersionID[:min(8, len(newFile.VersionID))],
			Comments: comments,
		})
		if err != nil {
			writeStoreError(w, "generate track-changes docx", err)
			return
		}
		filename := strings.TrimSuffix(wordFilename(newFile.Path), ".docx") + "-track-changes.docx"
		w.Header().Set("Content-Type", wordContentType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
		w.Header().Set("Content-Length", strconv.Itoa(len(docxBytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(docxBytes)
	})
	mux.HandleFunc(projectsPath+"/{id}/export/docx-diff", methodNotAllowed("POST"))

	// 11. GET /api/v1/projects/{id}/lessons & POST /api/v1/projects/{id}/lessons/promote
	mux.HandleFunc("GET "+projectsPath+"/{id}/lessons", func(w http.ResponseWriter, r *http.Request) {
		projectID := r.PathValue("id")
		if _, err := store.getProject(r.Context(), projectID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
				return
			}
			writeStoreError(w, "lookup project for lessons", err)
			return
		}
		content, entries, err := store.loadProjectLessons(r.Context(), projectID)
		if err != nil {
			writeStoreError(w, "load project lessons", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"path":          lessonsLearnedPath,
			"content":       content,
			"entries":       entries,
			"allowedSkills": sortedPromoteSkills(),
		})
	})
	mux.HandleFunc("POST "+projectsPath+"/{id}/lessons/promote", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			TargetSkill string `json:"targetSkill"`
			Title       string `json:"title"`
			RuleBody    string `json:"ruleBody"`
		}
		if !readJSON(w, r, &input, 16<<10) {
			return
		}
		if _, err := store.getProject(r.Context(), r.PathValue("id")); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
				return
			}
			writeStoreError(w, "lookup project for lesson promote", err)
			return
		}
		_, err := promoteLessonToGlobalSkill(bridge.RepoAgentsDir, input.TargetSkill, input.Title, input.RuleBody)
		if err != nil {
			writeError(w, http.StatusBadRequest, "PROMOTE_LESSON_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"targetSkill": input.TargetSkill,
			"message":     "已将人工审核通过的避坑经验正式晋升至全局 Skill。",
		})
	})
	mux.HandleFunc(projectsPath+"/{id}/lessons/promote", methodNotAllowed("POST"))
}

func sanitizeHostDBStatus(st ccswitch.HostDBStatus) ccswitch.HostDBStatus {
	st.Isolated = true
	st.ProvenaDir = ".provena"
	if st.HostPath != "" {
		st.HostPath = "~/.cc-switch/cc-switch.db"
	}
	if st.SharedMode {
		st.ActiveDBPath = "~/.cc-switch/cc-switch.db (只读共享) + .provena/cc-switch/cc-switch.db"
	} else {
		st.ActiveDBPath = ".provena/cc-switch/cc-switch.db"
	}
	return st
}

func writeTraceSSEEvent(w http.ResponseWriter, flusher http.Flusher, ev executor.ExecEvent) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Kind, payload)
	flusher.Flush()
}
