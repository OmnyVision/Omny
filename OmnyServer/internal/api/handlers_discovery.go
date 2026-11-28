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

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	templates, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": templates})
}

func (s *Server) createTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var t model.Template
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateTemplate(r.Context(), t)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteTemplate(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) linkTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	hostID, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		TemplateID uint64 `json:"templateid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if err := s.store.LinkTemplate(r.Context(), hostID, body.TemplateID); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}

	// Материализуем элементы шаблона на хост (идемпотентно).
	materialized := 0
	resolver := tmpl.NewResolver(s.store)
	if effective, err := resolver.EffectiveConfig(r.Context(), body.TemplateID); err == nil {
		if n, err := s.store.MaterializeTemplateItems(r.Context(), hostID, body.TemplateID, effective.Items); err == nil {
			materialized = n
		} else {
			s.log.Error().Err(err).Msg("materialize template items")
		}
	} else {
		s.log.Error().Err(err).Msg("resolve template effective config")
	}

	s.reloadCache(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"hostid": hostID, "templateid": body.TemplateID, "materialized": materialized}})
}

// unlinkTemplate отвязывает шаблон от хоста и удаляет материализованные элементы.
func (s *Server) unlinkTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	hostID, ok := parseID(w, r)
	if !ok {
		return
	}
	templateID, ok := parseTemplateID(w, r)
	if !ok {
		return
	}
	if err := s.store.UnlinkTemplate(r.Context(), hostID, templateID); err != nil {
		writeStoreError(w, err)
		return
	}
	if _, err := s.store.RemoveTemplateItems(r.Context(), hostID, templateID); err != nil {
		s.log.Error().Err(err).Msg("remove template items")
	}
	s.reloadCache(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

// parseTemplateID извлекает templateid из URL-параметра.
func parseTemplateID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "templateid"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid templateid"))
		return 0, false
	}
	return id, true
}

func (s *Server) listHostTemplates(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	hostID, ok := parseID(w, r)
	if !ok {
		return
	}
	templates, err := s.store.ListHostTemplates(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": templates})
}

func (s *Server) listAutoRegRules(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	rules, err := s.store.ListAutoRegRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": rules})
}

func (s *Server) createAutoRegRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var rule model.AutoRegRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateAutoRegRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listDiscoveryRules(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	rules, err := s.store.ListDiscoveryRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": rules})
}

func (s *Server) createDiscoveryRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var rule model.DiscoveryRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateDiscoveryRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listDiscoveredHosts(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	hosts, err := s.store.ListDiscoveredHosts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": hosts})
}
