package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func (s *Server) listTriggers(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	triggers, err := s.store.ListTriggers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": triggers})
}

func (s *Server) createTrigger(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var t model.Trigger
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if t.Expression == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "expression is required"))
		return
	}
	if _, err := trigger.Parse(t.Expression); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateTrigger(r.Context(), t)
	if errors.Is(err, store.ErrTriggerConfig) {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.audit(r, "create", "trigger", &created.TriggerID, created.Description)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getTrigger(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	t, err := s.store.GetTrigger(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": t})
}

func (s *Server) deleteTrigger(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteTrigger(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listProblems(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	problems, err := s.store.ListProblems(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": problems})
}

func (s *Server) ackProblem(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.AckProblem(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"eventid": id}})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	events, err := s.store.ListEvents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": events})
}
