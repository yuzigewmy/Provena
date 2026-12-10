package workbench

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"research-agent/internal/ccswitch"
	"research-agent/internal/executor"
)

type publicEngineStatus struct {
	ComponentID string `json:"componentId"`
	Status      string `json:"status"`
	Source      string `json:"source"`
	Version     string `json:"version,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Message     string `json:"message"`
}

func sanitizeEngineStatuses(items []executor.EngineStatus) ([]publicEngineStatus, bool) {
	out := make([]publicEngineStatus, 0, len(items))
	allReady := len(items) > 0
	for _, st := range items {
		if st.Status != "ready" && st.Status != "fallback" {
			allReady = false
		}
		out = append(out, publicEngineStatus{
			ComponentID: st.ComponentID,
			Status:      st.Status,
			Source:      st.Source,
			Version:     st.Version,
			Bytes:       st.Bytes,
			SHA256:      st.SHA256,
			Message:     st.Message,
		})
	}
	return out, allReady
}

type publicCCSwitchStatus struct {
	ActiveMode          string `json:"activeMode"`
	HostDBDetected      bool   `json:"hostDbDetected"`
	TotalProfiles       int    `json:"totalProfiles"`
	ConfiguredProfiles  int    `json:"configuredProfiles"`
	ClaudeProfileCount  int    `json:"claudeProfileCount"`
	CodexProfileCount   int    `json:"codexProfileCount"`
	LastModifiedRFC3339 string `json:"lastModified,omitempty"`
}

func toPublicCCSwitchStatus(st ccswitch.StatusReport) publicCCSwitchStatus {
	return publicCCSwitchStatus{
		ActiveMode:          st.ActiveMode,
		HostDBDetected:      st.HostDBDetected,
		TotalProfiles:       st.TotalProfiles,
		ConfiguredProfiles:  st.ConfiguredProfiles,
		ClaudeProfileCount:  st.ClaudeProfileCount,
		CodexProfileCount:   st.CodexProfileCount,
		LastModifiedRFC3339: st.LastModifiedRFC3339,
	}
}

func (s *Store) registerExecutorAndCCSwitch(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/executor/status", s.handleExecutorStatus)
	mux.HandleFunc("/api/v1/executor/status", methodNotAllowed("GET, HEAD"))

	mux.HandleFunc("GET /api/v1/executor/routing", s.handleGetExecutorRouting)
	mux.HandleFunc("PUT /api/v1/executor/routing", s.handlePutExecutorRouting)
	mux.HandleFunc("/api/v1/executor/routing", methodNotAllowed("GET, HEAD, PUT"))

	mux.HandleFunc("POST /api/v1/executor/adversarial-check", s.handleAdversarialCheck)
	mux.HandleFunc("/api/v1/executor/adversarial-check", methodNotAllowed("POST"))

	mux.HandleFunc("GET /api/v1/ccswitch/profiles", s.handleListCCSwitchProfiles)
	mux.HandleFunc("POST /api/v1/ccswitch/profiles", s.handleUpsertCCSwitchProfile)
	mux.HandleFunc("/api/v1/ccswitch/profiles", methodNotAllowed("GET, HEAD, POST"))

	mux.HandleFunc("POST /api/v1/ccswitch/profiles/import-host", s.handleImportHostCCSwitchProfiles)
	mux.HandleFunc("/api/v1/ccswitch/profiles/import-host", methodNotAllowed("POST"))

	mux.HandleFunc("POST /api/v1/ccswitch/mode", s.handleSetCCSwitchMode)
	mux.HandleFunc("/api/v1/ccswitch/mode", methodNotAllowed("POST"))

	mux.HandleFunc("DELETE /api/v1/ccswitch/profiles/{appType}/{id}", s.handleDeleteCCSwitchProfile)
	mux.HandleFunc("/api/v1/ccswitch/profiles/{appType}/{id}", methodNotAllowed("DELETE"))

	mux.HandleFunc("POST /api/v1/ccswitch/profiles/{appType}/{id}/probe", s.handleProbeCCSwitchProfile)
	mux.HandleFunc("/api/v1/ccswitch/profiles/{appType}/{id}/probe", methodNotAllowed("POST"))

	mux.HandleFunc("POST /api/v1/ccswitch/activate-host", s.handleActivateHostCCSwitchProfile)
	mux.HandleFunc("/api/v1/ccswitch/activate-host", methodNotAllowed("POST"))

	mux.HandleFunc("POST /api/v1/projects/{id}/lessons/promote", s.handlePromoteProjectLesson)
	mux.HandleFunc("/api/v1/projects/{id}/lessons/promote", methodNotAllowed("POST"))

	mux.HandleFunc("GET /api/v1/projects/{id}/blackboard", s.handleGetProjectBlackboard)
	mux.HandleFunc("PUT /api/v1/projects/{id}/blackboard", s.handlePutProjectBlackboard)
	mux.HandleFunc("/api/v1/projects/{id}/blackboard", methodNotAllowed("GET, HEAD, PUT"))

	mux.HandleFunc("GET /api/v1/projects/{id}/hitl", s.handleGetProjectHITL)
	mux.HandleFunc("PUT /api/v1/projects/{id}/hitl", s.handlePutProjectHITL)
	mux.HandleFunc("/api/v1/projects/{id}/hitl", methodNotAllowed("GET, HEAD, PUT"))

	mux.HandleFunc("GET /api/v1/projects/{id}/tasks/{taskId}/trace", s.handleGetTaskTrace)
	mux.HandleFunc("/api/v1/projects/{id}/tasks/{taskId}/trace", methodNotAllowed("GET, HEAD"))

	mux.HandleFunc("GET /api/v1/projects/{id}/reviews/{reviewId}/tickets", s.handleGetReviewTickets)
	mux.HandleFunc("/api/v1/projects/{id}/reviews/{reviewId}/tickets", methodNotAllowed("GET, HEAD"))

	mux.HandleFunc("POST /api/v1/projects/{id}/export/docx-diff", s.handleExportDocxDiff)
	mux.HandleFunc("/api/v1/projects/{id}/export/docx-diff", methodNotAllowed("POST"))
}

func (s *Store) handleExecutorStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rt, err := s.ExecutorRuntime()
	if err != nil {
		writeStoreError(w, "initialize executor runtime", err)
		return
	}
	engines, err := rt.ProbeEngines(ctx)
	if err != nil {
		writeStoreError(w, "probe executor engines", err)
		return
	}
	pubEngines, allReady := sanitizeEngineStatuses(engines)

	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch control plane", err)
		return
	}
	ccStatus, err := mgr.Status(ctx)
	if err != nil {
		writeStoreError(w, "read cc-switch status", err)
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
	routing, err := s.ListExecutorRouting(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	}
	if err != nil {
		writeStoreError(w, "read executor routing", err)
		return
	}

	writeJSON(w, http.StatusOK, struct {
		RuntimeReady bool                  `json:"runtimeReady"`
		Runtime      []publicEngineStatus  `json:"runtime"`
		CCSwitch     publicCCSwitchStatus  `json:"ccswitch"`
		Routing      []ExecutorRoleBinding `json:"routing"`
	}{
		RuntimeReady: allReady,
		Runtime:      pubEngines,
		CCSwitch:     toPublicCCSwitchStatus(ccStatus),
		Routing:      routing,
	})
}

func (s *Store) handleGetExecutorRouting(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.URL.Query().Get("projectId"))
	routing, err := s.ListExecutorRouting(r.Context(), projectID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	}
	if err != nil {
		writeStoreError(w, "list executor routing", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ProjectID string                `json:"projectId,omitempty"`
		Items     []ExecutorRoleBinding `json:"items"`
	}{
		ProjectID: projectID,
		Items:     routing,
	})
}

func (s *Store) handlePutExecutorRouting(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string                   `json:"projectId,omitempty"`
		Slots     []UpsertRoutingSlotInput `json:"slots"`
	}
	if !readJSON(w, r, &input, 32<<10) {
		return
	}
	updated, err := s.SaveExecutorRouting(r.Context(), input.ProjectID, input.Slots)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
	case errors.Is(err, ccswitch.ErrProfileNotFound):
		writeError(w, http.StatusUnprocessableEntity, "PROFILE_NOT_FOUND", err.Error())
	case errors.Is(err, ccswitch.ErrInvalidAppType):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case err != nil:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		writeJSON(w, http.StatusOK, struct {
			ProjectID string                `json:"projectId,omitempty"`
			Items     []ExecutorRoleBinding `json:"items"`
		}{
			ProjectID: strings.TrimSpace(input.ProjectID),
			Items:     updated,
		})
	}
}

func (s *Store) handleAdversarialCheck(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"projectId"`
		VersionID string `json:"versionId"`
		Waive     bool   `json:"waive"`
	}
	if !readJSON(w, r, &input, 4096) {
		return
	}
	if strings.TrimSpace(input.ProjectID) == "" || strings.TrimSpace(input.VersionID) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提供项目编号与被审稿件版本编号。")
		return
	}
	report, err := s.CheckBlindReviewAdversarial(r.Context(), input.ProjectID, input.VersionID, input.Waive)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目或稿件版本不存在。")
	case errors.Is(err, executor.ErrSameModelReviewWarning):
		writeError(w, http.StatusConflict, "SAME_MODEL_REVIEW_WARNING", err.Error())
	case err != nil:
		writeStoreError(w, "adversarial check", err)
	default:
		writeJSON(w, http.StatusOK, report)
	}
}

func (s *Store) handleListCCSwitchProfiles(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	appType := strings.TrimSpace(r.URL.Query().Get("appType"))
	profiles, err := mgr.ListProfiles(r.Context(), appType)
	if errors.Is(err, ccswitch.ErrInvalidAppType) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if err != nil {
		writeStoreError(w, "list cc-switch profiles", err)
		return
	}
	st, err := mgr.Status(r.Context())
	if err != nil {
		writeStoreError(w, "cc-switch status", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Status   publicCCSwitchStatus `json:"status"`
		Profiles []ccswitch.Profile   `json:"profiles"`
	}{
		Status:   toPublicCCSwitchStatus(st),
		Profiles: profiles,
	})
}

func (s *Store) handleUpsertCCSwitchProfile(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	var input ccswitch.UpsertProfileInput
	if !readJSON(w, r, &input, 16<<10) {
		return
	}
	saved, err := mgr.UpsertProfile(r.Context(), input)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Store) handleDeleteCCSwitchProfile(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	err = mgr.DeleteProfile(r.Context(), r.PathValue("appType"), r.PathValue("id"))
	switch {
	case errors.Is(err, ccswitch.ErrProfileNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, ccswitch.ErrInvalidAppType), errors.Is(err, ccswitch.ErrInvalidProfileID):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case err != nil:
		writeStoreError(w, "delete cc-switch profile", err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (s *Store) handleImportHostCCSwitchProfiles(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	res, err := mgr.ImportHostProfiles(r.Context())
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "HOST_IMPORT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Store) handleSetCCSwitchMode(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	var input struct {
		ShareHostDB bool `json:"shareHostDb"`
	}
	if !readJSON(w, r, &input, 1024) {
		return
	}
	st, err := mgr.SetUseHostDB(r.Context(), input.ShareHostDB)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "CCSWITCH_MODE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toPublicCCSwitchStatus(st))
}

func (s *Store) handleProbeCCSwitchProfile(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	report, err := mgr.ProbeProfile(r.Context(), r.PathValue("appType"), r.PathValue("id"))
	switch {
	case errors.Is(err, ccswitch.ErrProfileNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, ccswitch.ErrProfileNoAuth):
		writeError(w, http.StatusUnprocessableEntity, "PROFILE_UNCONFIGURED", err.Error())
	case err != nil:
		writeError(w, http.StatusBadGateway, "PROBE_FAILED", report.Message)
	default:
		writeJSON(w, http.StatusOK, report)
	}
}

func (s *Store) handleActivateHostCCSwitchProfile(w http.ResponseWriter, r *http.Request) {
	mgr, err := s.CCSwitch()
	if err != nil {
		writeStoreError(w, "open cc-switch", err)
		return
	}
	var input struct {
		AppType   string `json:"appType"`
		ProfileID string `json:"profileId"`
	}
	if !readJSON(w, r, &input, 2048) {
		return
	}
	receipt, err := mgr.ActivateHostDefault(r.Context(), input.AppType, input.ProfileID)
	switch {
	case errors.Is(err, ccswitch.ErrProfileNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, ccswitch.ErrProfileNoAuth):
		writeError(w, http.StatusUnprocessableEntity, "PROFILE_UNCONFIGURED", err.Error())
	case errors.Is(err, ccswitch.ErrInvalidAppType):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case err != nil:
		writeStoreError(w, "activate host cc-switch profile", err)
	default:
		// Redact absolute host user paths in HTTP response to maintain strict path hygiene.
		baseNames := make([]string, 0, len(receipt.WrittenFiles))
		for _, p := range receipt.WrittenFiles {
			baseNames = append(baseNames, filepath.Base(filepath.Dir(p))+string(os.PathSeparator)+filepath.Base(p))
		}
		receipt.WrittenFiles = baseNames
		writeJSON(w, http.StatusOK, receipt)
	}
}

func (s *Store) handlePromoteProjectLesson(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.PathValue("id"))
	var input PromoteLessonInput
	if !readJSON(w, r, &input, 8<<10) {
		return
	}
	receipt, err := s.PromoteProjectLessonToGlobalSkill(r.Context(), projectID, input)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
	case err != nil:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		writeJSON(w, http.StatusOK, receipt)
	}
}

func (s *Store) handleGetProjectBlackboard(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.getProject(r.Context(), projectID); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	} else if err != nil {
		writeStoreError(w, "load project", err)
		return
	}
	bb, sha, err := s.LoadProjectBlackboard(r.Context(), projectID)
	if err != nil {
		writeStoreError(w, "load project blackboard", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ProjectID  string               `json:"projectId"`
		SHA256     string               `json:"sha256,omitempty"`
		Blackboard ManuscriptBlackboard `json:"blackboard"`
	}{
		ProjectID:  projectID,
		SHA256:     sha,
		Blackboard: bb,
	})
}

func (s *Store) handlePutProjectBlackboard(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.PathValue("id"))
	var bb ManuscriptBlackboard
	if !readJSON(w, r, &bb, 256<<10) {
		return
	}
	doc, err := s.SaveProjectBlackboard(r.Context(), projectID, bb)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
	case err != nil:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		writeJSON(w, http.StatusOK, struct {
			ProjectID  string               `json:"projectId"`
			VersionID  string               `json:"versionId"`
			SHA256     string               `json:"sha256"`
			Blackboard ManuscriptBlackboard `json:"blackboard"`
		}{
			ProjectID:  projectID,
			VersionID:  doc.VersionID,
			SHA256:     doc.SHA256,
			Blackboard: bb,
		})
	}
}
