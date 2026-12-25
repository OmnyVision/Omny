package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/lld"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func (s *Server) listLLDRules(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListLLDRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) getLLDRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	rule, err := s.store.GetLLDRule(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": rule})
}

func (s *Server) createLLDRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var rule model.LLDRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateLLDRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "lld_rule", &created.LLDRuleID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) updateLLDRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var rule model.LLDRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	rule.LLDRuleID = id
	if err := s.store.UpdateLLDRule(r.Context(), rule); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": rule})
}

func (s *Server) deleteLLDRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteLLDRule(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// runLLDRule запускает LLD-движок для правила.
func (s *Server) runLLDRule(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	rule, err := s.store.GetLLDRule(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	engine := lld.NewEngine(s.store)
	res, err := engine.Run(r.Context(), rule)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, api.NewError(api.CodeConflict, "discovery ownership conflict"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	// Перезагружаем кэш, чтобы новые элементы стали видны trapper'у (active checks).
	s.reloadCache(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"result": res})
}

func (s *Server) listLLDRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListLLDRuns(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) listItemPrototypes(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListItemPrototypes(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createItemPrototype(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var p model.ItemPrototype
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	p.LLDRuleID = id
	created, err := s.store.CreateItemPrototype(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listTriggerPrototypes(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListTriggerPrototypes(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createTriggerPrototype(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var p model.TriggerPrototype
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	p.LLDRuleID = id
	created, err := s.store.CreateTriggerPrototype(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listLLDFilters(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListLLDFilters(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createLLDFilter(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var f model.LLDFilter
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	f.LLDRuleID = id
	created, err := s.store.CreateLLDFilter(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listLLDOverrides(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListLLDOverrides(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createLLDOverride(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var o model.LLDOverride
	if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	o.LLDRuleID = id
	created, err := s.store.CreateLLDOverride(r.Context(), o)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listDiscoveredObjects(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	ruleID := r.URL.Query().Get("lld_ruleid")
	if ruleID == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "lld_ruleid required"))
		return
	}
	id, err := strconv.ParseUint(ruleID, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid lld_ruleid"))
		return
	}
	out, err := s.store.ListDiscoveredObjects(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}
