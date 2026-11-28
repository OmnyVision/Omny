package api

import (
	"net/http"
	"strconv"

	"omny.dev/pkg/api"
)

// queryLogs возвращает логи ВМ с пагинацией (max 20) и фильтром по source.
func (s *Server) queryLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	q := r.URL.Query()

	hostID, err := strconv.ParseUint(q.Get("hostid"), 10, 64)
	if err != nil || hostID == 0 {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "hostid required"))
		return
	}

	source := q.Get("source")

	var from, till int64
	if v := q.Get("from"); v != "" {
		from, _ = strconv.ParseInt(v, 10, 64)
	}
	if v := q.Get("till"); v != "" {
		till, _ = strconv.ParseInt(v, 10, 64)
	}

	limit := 20
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 20 {
		limit = 20
	}

	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}

	entries, total, err := s.store.QueryLogs(r.Context(), hostID, source, from, till, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": entries, "total": total})
}
