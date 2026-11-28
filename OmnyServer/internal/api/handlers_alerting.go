package api

import (
	"encoding/json"
	"net/http"
	"time"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
)

// createdBy возвращает ID текущего пользователя для аудита.
func (s *Server) createdBy(r *http.Request) *uint64 {
	if c := currentUser(r); c != nil {
		return &c.UserID
	}
	return nil
}

// --- Media types ---

func (s *Server) listMediaTypes(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListMediaTypes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) getMediaType(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	m, err := s.store.GetMediaType(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": m})
}

func (s *Server) createMediaType(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var m model.MediaType
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	m.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateMediaType(r.Context(), m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "mediatype", &created.MediaTypeID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) updateMediaType(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var m model.MediaType
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	m.MediaTypeID = id
	if err := s.store.UpdateMediaType(r.Context(), m); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": m})
}

func (s *Server) deleteMediaType(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMediaType(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Actions ---

func (s *Server) listActions(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListActions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) getAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	a, err := s.store.GetAction(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	conditions, err := s.store.ListActionConditions(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	operations, err := s.store.ListActionOperations(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":     a,
		"conditions": conditions,
		"operations": operations,
	})
}

func (s *Server) createAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var a model.Action
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	a.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateAction(r.Context(), a)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "action", &created.ActionID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) updateAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var a model.Action
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	a.ActionID = id
	if err := s.store.UpdateAction(r.Context(), a); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": a})
}

func (s *Server) deleteAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteAction(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Alerts ---

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListAlerts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) getAlert(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	a, err := s.store.GetAlert(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": a})
}

func (s *Server) retryAlert(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	a, err := s.store.GetAlert(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	a.Status = 0
	a.NextAttemptAt = time.Now().Unix()
	if err := s.store.UpdateAlert(r.Context(), a); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": a})
}

func (s *Server) listAlertDeliveries(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListAlertDeliveries(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

// --- Time periods ---

func (s *Server) listTimePeriods(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListTimePeriods(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createTimePeriod(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var t model.TimePeriod
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateTimePeriod(r.Context(), t)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "timeperiod", &created.TimePeriodID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getTimePeriod(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	t, err := s.store.GetTimePeriod(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": t})
}

func (s *Server) updateTimePeriod(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var t model.TimePeriod
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	t.TimePeriodID = id
	if err := s.store.UpdateTimePeriod(r.Context(), t); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": t})
}

func (s *Server) deleteTimePeriod(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteTimePeriod(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Maintenance windows ---

func (s *Server) listMaintenanceWindows(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListMaintenanceWindows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var m model.MaintenanceWindow
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	m.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateMaintenanceWindow(r.Context(), m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "maintenance", &created.MaintenanceID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) updateMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var m model.MaintenanceWindow
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	m.MaintenanceID = id
	if err := s.store.UpdateMaintenanceWindow(r.Context(), m); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": m})
}

func (s *Server) deleteMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMaintenanceWindow(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Suppressions ---

func (s *Server) listEventSuppressions(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListEventSuppressions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createEventSuppression(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var sup model.EventSuppression
	if err := json.NewDecoder(r.Body).Decode(&sup); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	sup.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateEventSuppression(r.Context(), sup)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "suppression", &created.SuppressionID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getEventSuppression(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	sup, err := s.store.GetEventSuppression(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": sup})
}

func (s *Server) updateEventSuppression(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var sup model.EventSuppression
	if err := json.NewDecoder(r.Body).Decode(&sup); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	sup.SuppressionID = id
	if err := s.store.UpdateEventSuppression(r.Context(), sup); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": sup})
}

func (s *Server) deleteEventSuppression(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteEventSuppression(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Correlations ---

func (s *Server) listEventCorrelations(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListEventCorrelations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createEventCorrelation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var c model.EventCorrelation
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	c.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateEventCorrelation(r.Context(), c)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "correlation", &created.CorrelationID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) getEventCorrelation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	c, err := s.store.GetEventCorrelation(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": c})
}

func (s *Server) updateEventCorrelation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var c model.EventCorrelation
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	c.CorrelationID = id
	if err := s.store.UpdateEventCorrelation(r.Context(), c); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": c})
}

func (s *Server) deleteEventCorrelation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteEventCorrelation(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listEventCorrelationLinks возвращает связанные события для события.
func (s *Server) listEventCorrelationLinks(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	links, err := s.store.ListCorrelationLinks(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": links})
}

// --- Escalations ---

func (s *Server) listEscalations(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListEscalations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createEscalation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var e model.Escalation
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	e.CreatedBy = s.createdBy(r)
	created, err := s.store.CreateEscalation(r.Context(), e)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "escalation", &created.EscalationID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) deleteEscalation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteEscalation(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getEscalation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	e, err := s.store.GetEscalation(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	steps, err := s.store.ListEscalationSteps(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": e, "steps": steps})
}

func (s *Server) updateEscalation(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var e model.Escalation
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	e.EscalationID = id
	if err := s.store.UpdateEscalation(r.Context(), e); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": e})
}

func (s *Server) listEscalationSteps(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	steps, err := s.store.ListEscalationSteps(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": steps})
}

func (s *Server) addEscalationStep(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var step model.EscalationStep
	if err := json.NewDecoder(r.Body).Decode(&step); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	step.EscalationID = id
	created, err := s.store.AddEscalationStep(r.Context(), step)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

// listAlertEscalations возвращает историю доставок эскалации для alert.
func (s *Server) listAlertEscalations(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	deliveries, err := s.store.ListAlertDeliveries(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": deliveries})
}

// --- Notification templates ---

func (s *Server) listNotificationTemplates(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	out, err := s.store.ListNotificationTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createNotificationTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var t model.NotificationTemplate
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateNotificationTemplate(r.Context(), t)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	s.audit(r, "create", "notification_template", &created.TemplateID, created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) deleteNotificationTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteNotificationTemplate(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- User media ---

func (s *Server) listUserMedia(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	userID, ok := parseID(w, r)
	if !ok {
		return
	}
	out, err := s.store.ListUserMedia(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

func (s *Server) createUserMedia(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var u model.UserMedia
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	created, err := s.store.CreateUserMedia(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) deleteUserMedia(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteUserMedia(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
