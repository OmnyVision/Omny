package api

import (
	"net/http"
	"time"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/monitoring"
)

// summary возвращает агрегированное состояние fleet (freshness/availability).
func (s *Server) monitoringSummary(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	ctx := r.Context()

	hosts, err := s.store.ListHosts(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	items, err := s.store.ListItemsWithState(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	openProblems, err := s.store.CountOpenProblems(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}

	mon := monitoring.Compute(nowEpoch(), items)
	summary := monitoring.BuildSummary(hosts, mon, openProblems)

	writeJSON(w, http.StatusOK, map[string]any{"result": summary})
}

func nowEpoch() int64 {
	return time.Now().Unix()
}
