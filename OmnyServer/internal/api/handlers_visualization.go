package api

import (
	"encoding/json"
	"net/http"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
)

func (s *Server) listDashboards(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	dashboards, err := s.store.ListDashboards(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": dashboards})
}

func (s *Server) createDashboard(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var d model.Dashboard
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateDashboard(r.Context(), d)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listWidgets(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	widgets, err := s.store.ListWidgets(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": widgets})
}

func (s *Server) createWidget(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var widget model.Widget
	if err := json.NewDecoder(r.Body).Decode(&widget); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	widget.DashboardID = id
	created, err := s.store.CreateWidget(r.Context(), widget)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	services, err := s.store.ListServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": services})
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var svc model.Service
	if err := json.NewDecoder(r.Body).Decode(&svc); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateService(r.Context(), svc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}
