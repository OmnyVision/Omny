package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"omny.dev/pkg/api"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/monitoring"
	"omny.dev/server/internal/store"
)

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}

	ctx := r.Context()
	q := r.URL.Query()
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	freshness := q.Get("freshness")
	availability := q.Get("availability")
	problems := q.Get("problems") // "" | "any" | "critical"
	missing := q.Get("missing")   // "1"/"true" — только хосты с недостающими метриками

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
	problemCounts, err := s.store.ListHostProblemCounts(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	templateNames, err := s.store.ListTemplateNamesByHost(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	groupNames, err := s.store.ListGroupNamesByHost(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}

	mon := monitoring.Compute(nowEpoch(), items)

	enriched := make([]model.HostListItem, 0, len(hosts))
	for _, h := range hosts {
		m := mon[h.HostID]
		if m == nil {
			m = defaultHostMonitoring(h.Status)
		}
		pc := problemCounts[h.HostID]

		if search != "" {
			n := strings.ToLower(h.Name)
			vn := strings.ToLower(h.VisibleName)
			d := strings.ToLower(h.Description)
			if !strings.Contains(n, search) && !strings.Contains(vn, search) && !strings.Contains(d, search) {
				continue
			}
		}
		if freshness != "" && m.Freshness != freshness {
			continue
		}
		if availability != "" && m.Availability != availability {
			continue
		}
		switch problems {
		case "any":
			if pc.Total == 0 {
				continue
			}
		case "critical":
			if pc.Critical == 0 {
				continue
			}
		}
		if (missing == "1" || missing == "true") && m.MissingMetrics == 0 {
			continue
		}

		enriched = append(enriched, model.HostListItem{
			Host:             h,
			LastReceivedAt:   m.LastReceivedAt,
			ExpectedInterval: m.ExpectedInterval,
			Freshness:        m.Freshness,
			FreshnessAge:     m.FreshnessAge,
			Availability:     m.Availability,
			ReceivedMetrics:  m.ReceivedMetrics,
			ExpectedMetrics:  m.ExpectedMetrics,
			MissingMetrics:   m.MissingMetrics,
			StaleMetrics:     m.StaleMetrics,
			ProblemCount:     pc.Total,
			CriticalProblems: pc.Critical,
			Templates:        strSliceOrEmpty(templateNames[h.HostID]),
			Groups:           strSliceOrEmpty(groupNames[h.HostID]),
		})
	}

	total := len(enriched)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": enriched[start:end], "total": total})
}

// defaultHostMonitoring возвращает состояние для хоста без элементов.
func defaultHostMonitoring(status int) *model.HostMonitoring {
	m := &model.HostMonitoring{Freshness: "never_received", Availability: "unknown"}
	if status != 0 {
		m.Freshness = "disabled"
		m.Availability = "disabled"
	}
	return m
}

func strSliceOrEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var h model.Host
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateHost(r.Context(), h)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	if s.cache != nil {
		s.cache.AddHost(created)
	}
	s.audit(r, "create", "host", &created.HostID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	h, err := s.store.GetHost(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": h})
}

func (s *Server) updateHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var h model.Host
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	h.HostID = id
	if err := s.store.UpdateHost(r.Context(), h); err != nil {
		writeStoreError(w, err)
		return
	}
	if s.cache != nil {
		s.cache.AddHost(h)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": h})
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteHost(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	if s.cache != nil {
		s.cache.RemoveHost(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var items []model.Item
	var err error
	if hostIDStr := r.URL.Query().Get("hostid"); hostIDStr != "" {
		hostID, perr := strconv.ParseUint(hostIDStr, 10, 64)
		if perr != nil {
			writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid hostid"))
			return
		}
		items, err = s.store.ListItemsByHost(r.Context(), hostID)
	} else {
		limit, offset, perr := parsePagination(r)
		if perr != nil {
			writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, perr.Error()))
			return
		}
		items, err = s.store.ListItemsPage(r.Context(), limit, offset)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": items})
}

func (s *Server) createItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var it model.Item
	if err := json.NewDecoder(r.Body).Decode(&it); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateItem(r.Context(), it)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	if s.cache != nil {
		s.cache.AddItem(created)
	}
	s.audit(r, "create", "item", &created.ItemID, created.Key)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	it, err := s.store.GetItem(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": it})
}

func (s *Server) updateItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var it model.Item
	if err := json.NewDecoder(r.Body).Decode(&it); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	it.ItemID = id
	if err := s.store.UpdateItem(r.Context(), it); err != nil {
		writeStoreError(w, err)
		return
	}
	if s.cache != nil {
		s.cache.AddItem(it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": it})
}

func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteItem(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	if s.cache != nil {
		s.cache.RemoveItem(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) queryHistory(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	q := r.URL.Query()

	itemIDs, err := parseIDList(q.Get("itemids"))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid itemids"))
		return
	}
	from, err := strconv.ParseInt(q.Get("time_from"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid time_from"))
		return
	}
	till, err := strconv.ParseInt(q.Get("time_till"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid time_till"))
		return
	}

	values, err := s.store.QueryHistory(r.Context(), itemIDs, from, till)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": values})
}

// Импорт истории (пакетный, для миграции).

func (s *Server) importHistory(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	if !s.writer.Acquire() {
		writeError(w, http.StatusServiceUnavailable, api.NewError(api.CodeInternal, "receiver busy"))
		return
	}
	defer s.writer.Release()
	type record struct {
		model.HistoryValue
		SampleID string `json:"sample_id"`
	}
	var body struct {
		Destination string                  `json:"destination"`
		BatchID     string                  `json:"batch_id"`
		Values      history.Records[record] `json:"values"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, history.MaxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, api.NewError(api.CodeInvalidRequest, "cannot read import batch"))
		return
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Values == nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid import batch"))
		return
	}
	if body.Destination != "" {
		id, err := s.store.ImportDestination(r.Context())
		if err != nil {
			writeError(w, 500, api.NewError(api.CodeInternal, "cannot read destination identity"))
			return
		}
		if id != body.Destination || body.BatchID == "" {
			writeError(w, 409, api.NewError(api.CodeInvalidRequest, "import destination or batch mismatch"))
			return
		}
	}
	for _, v := range body.Values {
		if v.Clock <= 0 {
			writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "clock must be a positive Unix timestamp"))
			return
		}
	}
	if body.BatchID == "" {
		values := make([]model.HistoryValue, 0, len(body.Values))
		for _, v := range body.Values {
			if v.SampleID != "" {
				writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "missing batch_id"))
				return
			}
			values = append(values, v.HistoryValue)
		}
		if err := s.store.InsertHistory(r.Context(), values); err != nil {
			writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": map[string]int{"imported": len(values)}})
		return
	}
	samples := make([]store.Sample, 0, len(body.Values))
	for _, v := range body.Values {
		sample := history.LocalSample("import", v.SampleID, v.HistoryValue)
		item, ok := s.cache.Item(v.ItemID)
		if !ok {
			sample.Reason = "configuration_unavailable"
		} else if item.ValueType != v.ValueType {
			sample.Reason = "invalid_value_type"
		}
		samples = append(samples, sample)
	}
	report, err := s.writer.Write(r.Context(), body.BatchID, samples)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"imported": report.Processed, "rejected": rejectedCount(report.Results), "batch_id": body.BatchID, "results": report.Results}})
}

func (s *Server) queryTrends(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	q := r.URL.Query()

	itemIDs, err := parseIDList(q.Get("itemids"))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid itemids"))
		return
	}
	from, err := strconv.ParseInt(q.Get("time_from"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid time_from"))
		return
	}
	till, err := strconv.ParseInt(q.Get("time_till"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid time_till"))
		return
	}

	trends, err := s.store.QueryTrends(r.Context(), itemIDs, from, till)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": trends})
}

// parsePagination извлекает limit/offset из query-параметров.
// По умолчанию limit=100, offset=0; максимум limit=1000.
func parsePagination(r *http.Request) (int, int, error) {
	limit := 100
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, 0, errors.New("invalid limit")
		}
		if n > 1000 {
			n = 1000
		}
		limit = n
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return 0, 0, errors.New("invalid offset")
		}
		offset = n
	}
	return limit, offset, nil
}

func parseID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid id"))
		return 0, false
	}
	return id, true
}

func parseIDList(s string) ([]uint64, error) {
	if s == "" {
		return nil, errors.New("empty")
	}
	parts := strings.Split(s, ",")
	out := make([]uint64, 0, len(parts))
	for _, p := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func writeStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, model.ErrInvalidRule) {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, api.NewError(api.CodeNotFound, "not found"))
		return
	}
	writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
}

func rejectedCount(results []protocol.SampleResult) int {
	n := 0
	for _, r := range results {
		if r.Status == "rejected" {
			n++
		}
	}
	return n
}
func (s *Server) importInfo(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, err := s.store.ImportDestination(r.Context())
	if err != nil {
		writeError(w, 500, api.NewError(api.CodeInternal, "cannot read destination identity"))
		return
	}
	writeJSON(w, 200, map[string]any{"result": map[string]any{"version": 1, "destination": id}})
}
func (s *Server) historySummary(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	q := r.URL.Query()
	id, e := strconv.ParseUint(q.Get("itemid"), 10, 64)
	from, e2 := strconv.ParseInt(q.Get("from"), 10, 64)
	till, e3 := strconv.ParseInt(q.Get("till"), 10, 64)
	if e != nil || e2 != nil || e3 != nil || id == 0 || from < 0 || till <= from {
		writeError(w, 400, api.NewError(api.CodeInvalidRequest, "invalid itemid or half-open interval"))
		return
	}
	sum, err := s.store.HistorySummary(r.Context(), id, from, till)
	if err != nil {
		writeError(w, 500, api.NewError(api.CodeInternal, "cannot summarize history"))
		return
	}
	writeJSON(w, 200, map[string]any{"result": sum})
}
