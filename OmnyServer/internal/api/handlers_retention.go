package api

import (
	"encoding/json"
	"net/http"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
)

// --- Retention policies ---

func (s *Server) listRetentionPolicies(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListRetentionPolicies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var pol model.RetentionPolicy
	if err := json.NewDecoder(r.Body).Decode(&pol); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if pol.HistoryDays <= 0 {
		pol.HistoryDays = 90
	}
	if pol.TrendsDays <= 0 {
		pol.TrendsDays = 365
	}
	created, err := s.store.CreateRetentionPolicy(r.Context(), pol)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "retention_policy", &created.PolicyID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) updateRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var pol model.RetentionPolicy
	if err := json.NewDecoder(r.Body).Decode(&pol); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	pol.PolicyID = id
	if err := s.store.UpdateRetentionPolicy(r.Context(), pol); err != nil {
		writeStoreError(w, err)
		return
	}
	s.audit(r, "update", "retention_policy", &id, pol.Name)
	writeJSON(w, http.StatusOK, map[string]any{"result": pol})
}

func (s *Server) deleteRetentionPolicy(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteRetentionPolicy(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Retention bindings ---

func (s *Server) listRetentionBindings(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListRetentionBindings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) setRetentionBinding(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var b model.RetentionBinding
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	switch b.ScopeType {
	case "global", "group", "item":
	default:
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "scope_type must be global|group|item"))
		return
	}
	created, err := s.store.SetRetentionBinding(r.Context(), b)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "set", "retention_binding", &created.BindingID, created.ScopeType)
	writeJSON(w, http.StatusOK, map[string]any{"result": created})
}

func (s *Server) deleteRetentionBinding(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteRetentionBinding(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
