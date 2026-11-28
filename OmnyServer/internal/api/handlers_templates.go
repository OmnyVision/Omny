package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
	tmpl "omny.dev/server/internal/template"
)

// --- Effective config ---

func (s *Server) getTemplateEffective(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	resolver := tmpl.NewResolver(s.store)
	cfg, err := resolver.EffectiveConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": cfg})
}

// --- Template versions ---

func (s *Server) listTemplateVersions(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	versions, err := s.store.ListTemplateVersions(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": versions})
}

func (s *Server) createTemplateVersion(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	versions, err := s.store.ListTemplateVersions(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	next := 1
	for _, v := range versions {
		if v.Version >= next {
			next = v.Version + 1
		}
	}

	// Снимок полной effective-конфигурации (макросы + элементы + триггеры).
	resolver := tmpl.NewResolver(s.store)
	effective, err := resolver.EffectiveConfig(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	snapshot := map[string]any{
		"macros":   effective.Macros,
		"items":    effective.Items,
		"triggers": effective.Triggers,
	}

	created, err := s.store.CreateTemplateVersion(ctx, model.TemplateVersion{
		TemplateID: id,
		Version:    next,
		Status:     "draft",
		Config:     snapshot,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "template_version", &created.VersionID, "template "+strconv.FormatUint(id, 10))
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) publishTemplateVersion(w http.ResponseWriter, r *http.Request) {
	s.transitionTemplateVersion(w, r, "published", "publish")
}

// rollbackTemplateVersion восстанавливает указанную версию как опубликованную,
// архивируя текущую опубликованную и все остальные версии.
func (s *Server) rollbackTemplateVersion(w http.ResponseWriter, r *http.Request) {
	s.transitionTemplateVersion(w, r, "published", "rollback")
}

func (s *Server) transitionTemplateVersion(w http.ResponseWriter, r *http.Request, status, action string) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	version, ok := parseVersion(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.store.GetTemplateVersion(ctx, id, version); err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.ArchiveTemplateVersions(ctx, id, version); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	if err := s.store.UpdateTemplateVersionStatus(ctx, id, version, status); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, action, "template_version", nil, "template "+strconv.FormatUint(id, 10)+" v"+strconv.Itoa(version))
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"templateid": id, "version": version, "status": status}})
}

// --- Template macros ---

func (s *Server) listTemplateMacros(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	macros, err := s.store.ListTemplateMacros(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": macros})
}

func (s *Server) setTemplateMacro(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		Macro string `json:"macro"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if body.Macro == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "macro required"))
		return
	}
	if err := s.store.SetTemplateMacro(r.Context(), id, body.Macro, body.Value); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "set", "template_macro", nil, body.Macro)
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"templateid": id, "macro": body.Macro, "value": body.Value}})
}

// --- Template inheritance links ---

func (s *Server) linkParentTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		ParentTemplateID uint64 `json:"parent_templateid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if body.ParentTemplateID == 0 || body.ParentTemplateID == id {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid parent_templateid"))
		return
	}
	if err := s.store.LinkParentTemplate(r.Context(), id, body.ParentTemplateID); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "link", "template", nil, "template "+strconv.FormatUint(id, 10)+" -> "+strconv.FormatUint(body.ParentTemplateID, 10))
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"templateid": id, "parent_templateid": body.ParentTemplateID}})
}

func (s *Server) unlinkParentTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	parentID, ok := parseParentID(w, r)
	if !ok {
		return
	}
	if err := s.store.UnlinkParentTemplate(r.Context(), id, parentID); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseVersion(w http.ResponseWriter, r *http.Request) (int, bool) {
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid version"))
		return 0, false
	}
	return v, true
}

func parseParentID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "parentid"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid parentid"))
		return 0, false
	}
	return id, true
}
