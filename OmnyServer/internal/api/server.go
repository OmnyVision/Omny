package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/store"
)

// Server хранит зависимости REST API.
type Server struct {
	logsRoute      *history.LogRoute
	logsHTTP       string
	writer         *history.Writer
	store          store.Store
	cache          *cache.Config
	log            zerolog.Logger
	auth           *auth.Manager
	rateLimit      int
	rateWindow     time.Duration
	bodyLimit      int64
	onConfigChange func()
}

func New(st store.Store, c *cache.Config, log zerolog.Logger) *Server {
	return &Server{store: st, cache: c, log: log}
}

// Подключение общего приёмника возобновляемого импорта.
func (s *Server) SetLogRoute(route *history.LogRoute, addr string) {
	s.logsRoute = route
	s.logsHTTP = addr
}

func (s *Server) SetWriter(w *history.Writer) { s.writer = w }

// SetOnConfigChange подключает колбэк, вызываемый после изменения конфигурации
// (для синхронизации кэша между репликами через NATS).
func (s *Server) SetOnConfigChange(fn func()) { s.onConfigChange = fn }

// SetRateLimit включает rate limit (запросов в минуту) и лимит тела запроса.
func (s *Server) SetRateLimit(requestsPerMinute int, bodyLimitBytes int64) {
	s.rateLimit = requestsPerMinute
	s.bodyLimit = bodyLimitBytes
	if s.rateLimit > 0 {
		s.rateWindow = time.Minute
	}
}

// Router собирает HTTP-обработчик со всеми маршрутами.
func (s *Server) Router() *chi.Mux {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.loggingMiddleware)
	r.Use(BodyLimit(s.bodyLimit))
	if s.rateLimit > 0 {
		r.Use(RateLimit(s.rateLimit, s.rateWindow))
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/auth/login", s.login)
		r.With(s.optionalAuth).Post("/users", s.createUser) // bootstrap: первый пользователь создаётся без аутентификации.

		r.Group(func(r chi.Router) {
			r.Use(s.authMiddleware)

			r.Get("/hosts", s.listHosts)
			r.Get("/hosts/{id}", s.getHost)
			r.Get("/items", s.listItems)
			r.Get("/items/{id}", s.getItem)
			r.Get("/history/import-info", s.importInfo)
			r.Get("/history/summary", s.historySummary)
			r.Get("/history", s.queryHistory)
			r.Get("/trends", s.queryTrends)
			r.Get("/logs", s.queryLogs)
			r.Get("/triggers", s.listTriggers)
			r.Get("/triggers/{id}", s.getTrigger)
			r.Get("/problems", s.listProblems)
			r.Get("/events", s.listEvents)
			r.Get("/templates", s.listTemplates)
			r.Get("/templates/{id}/effective", s.getTemplateEffective)
			r.Get("/templates/{id}/versions", s.listTemplateVersions)
			r.Get("/templates/{id}/macros", s.listTemplateMacros)
			r.Get("/templates/{id}/compatibility", s.getTemplateCompatibility)
			r.Get("/hosts/{id}/templates", s.listHostTemplates)
			r.Get("/autoreg", s.listAutoRegRules)
			r.Get("/discoveryrules", s.listDiscoveryRules)
			r.Get("/discoveredhosts", s.listDiscoveredHosts)
			r.Get("/lld/rules", s.listLLDRules)
			r.Get("/lld/rules/{id}", s.getLLDRule)
			r.Get("/lld/rules/{id}/runs", s.listLLDRuns)
			r.Get("/lld/rules/{id}/item-prototypes", s.listItemPrototypes)
			r.Get("/lld/rules/{id}/trigger-prototypes", s.listTriggerPrototypes)
			r.Get("/lld/rules/{id}/filters", s.listLLDFilters)
			r.Get("/lld/rules/{id}/overrides", s.listLLDOverrides)
			r.Get("/discovered-objects", s.listDiscoveredObjects)
			r.Get("/dashboards", s.listDashboards)
			r.Get("/dashboards/{id}/widgets", s.listWidgets)
			r.Get("/services", s.listServices)
			r.Get("/users", s.listUsers)
			r.Get("/auditlog", s.listAuditLog)
			r.Get("/monitoring/summary", s.monitoringSummary)

			// Alerting (read)
			r.Get("/actions", s.listActions)
			r.Get("/actions/{id}", s.getAction)
			r.Get("/mediatypes", s.listMediaTypes)
			r.Get("/mediatypes/{id}", s.getMediaType)
			r.Get("/alerts", s.listAlerts)
			r.Get("/alerts/{id}", s.getAlert)
			r.Get("/alerts/{id}/deliveries", s.listAlertDeliveries)
			r.Get("/timeperiods", s.listTimePeriods)
			r.Get("/timeperiods/{id}", s.getTimePeriod)
			r.Get("/maintenance", s.listMaintenanceWindows)
			r.Get("/suppressions", s.listEventSuppressions)
			r.Get("/suppressions/{id}", s.getEventSuppression)
			r.Get("/correlations", s.listEventCorrelations)
			r.Get("/correlations/{id}", s.getEventCorrelation)
			r.Get("/events/{id}/correlations", s.listEventCorrelationLinks)
			r.Get("/escalations", s.listEscalations)
			r.Get("/escalations/{id}", s.getEscalation)
			r.Get("/escalations/{id}/steps", s.listEscalationSteps)
			r.Get("/alerts/{id}/escalations", s.listAlertEscalations)
			r.Get("/notification-templates", s.listNotificationTemplates)
			r.Get("/users/{id}/media", s.listUserMedia)
			r.Get("/retention-policies", s.listRetentionPolicies)
			r.Get("/retention-bindings", s.listRetentionBindings)

			r.Group(func(r chi.Router) {
				r.Use(s.requireRole(auth.RoleOperator))
				r.Post("/problems/{id}/ack", s.ackProblem)
			})

			r.Group(func(r chi.Router) {
				r.Use(s.requireRole(auth.RoleConfigAdmin))

				r.Post("/hosts", s.createHost)
				r.Put("/hosts/{id}", s.updateHost)
				r.Delete("/hosts/{id}", s.deleteHost)
				r.Post("/items", s.createItem)
				r.Put("/items/{id}", s.updateItem)
				r.Delete("/items/{id}", s.deleteItem)
				r.Post("/history/import", s.importHistory)
				r.Post("/triggers", s.createTrigger)
				r.Delete("/triggers/{id}", s.deleteTrigger)
				r.Post("/templates", s.createTemplate)
				r.Delete("/templates/{id}", s.deleteTemplate)
				r.Post("/templates/import", s.importTemplate)
				r.Post("/templates/validate", s.validateTemplate)
				r.Post("/templates/{id}/versions", s.createTemplateVersion)
				r.Post("/templates/{id}/versions/{v}/publish", s.publishTemplateVersion)
				r.Post("/templates/{id}/versions/{v}/rollback", s.rollbackTemplateVersion)
				r.Post("/templates/{id}/macros", s.setTemplateMacro)
				r.Post("/templates/{id}/links", s.linkParentTemplate)
				r.Delete("/templates/{id}/links/{parentid}", s.unlinkParentTemplate)
				r.Post("/hosts/{id}/templates", s.linkTemplate)
				r.Delete("/hosts/{id}/templates/{templateid}", s.unlinkTemplate)
				r.Post("/autoreg", s.createAutoRegRule)
				r.Post("/discoveryrules", s.createDiscoveryRule)
				r.Post("/lld/rules", s.createLLDRule)
				r.Put("/lld/rules/{id}", s.updateLLDRule)
				r.Delete("/lld/rules/{id}", s.deleteLLDRule)
				r.Post("/lld/rules/{id}/run", s.runLLDRule)
				r.Post("/lld/rules/{id}/item-prototypes", s.createItemPrototype)
				r.Post("/lld/rules/{id}/trigger-prototypes", s.createTriggerPrototype)
				r.Post("/lld/rules/{id}/filters", s.createLLDFilter)
				r.Post("/lld/rules/{id}/overrides", s.createLLDOverride)
				r.Post("/dashboards", s.createDashboard)
				r.Post("/dashboards/{id}/widgets", s.createWidget)
				r.Post("/services", s.createService)

				// Alerting (write)
				r.Post("/actions", s.createAction)
				r.Put("/actions/{id}", s.updateAction)
				r.Delete("/actions/{id}", s.deleteAction)
				r.Post("/mediatypes", s.createMediaType)
				r.Put("/mediatypes/{id}", s.updateMediaType)
				r.Delete("/mediatypes/{id}", s.deleteMediaType)
				r.Post("/alerts/{id}/retry", s.retryAlert)
				r.Post("/timeperiods", s.createTimePeriod)
				r.Put("/timeperiods/{id}", s.updateTimePeriod)
				r.Delete("/timeperiods/{id}", s.deleteTimePeriod)
				r.Post("/maintenance", s.createMaintenanceWindow)
				r.Put("/maintenance/{id}", s.updateMaintenanceWindow)
				r.Delete("/maintenance/{id}", s.deleteMaintenanceWindow)
				r.Post("/suppressions", s.createEventSuppression)
				r.Put("/suppressions/{id}", s.updateEventSuppression)
				r.Delete("/suppressions/{id}", s.deleteEventSuppression)
				r.Post("/correlations", s.createEventCorrelation)
				r.Put("/correlations/{id}", s.updateEventCorrelation)
				r.Delete("/correlations/{id}", s.deleteEventCorrelation)
				r.Post("/escalations", s.createEscalation)
				r.Put("/escalations/{id}", s.updateEscalation)
				r.Delete("/escalations/{id}", s.deleteEscalation)
				r.Post("/escalations/{id}/steps", s.addEscalationStep)
				r.Post("/notification-templates", s.createNotificationTemplate)
				r.Delete("/notification-templates/{id}", s.deleteNotificationTemplate)
				r.Post("/user-media", s.createUserMedia)
				r.Delete("/user-media/{id}", s.deleteUserMedia)
				r.Post("/retention-policies", s.createRetentionPolicy)
				r.Put("/retention-policies/{id}", s.updateRetentionPolicy)
				r.Delete("/retention-policies/{id}", s.deleteRetentionPolicy)
				r.Post("/retention-bindings", s.setRetentionBinding)
				r.Delete("/retention-bindings/{id}", s.deleteRetentionBinding)
			})
		})
	})

	return r
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.log.Info().
			Str("method", r.Method).
			Str("path", r.URL.Path).
			Dur("duration", time.Since(start)).
			Msg("request")
	})
}

// reloadCache обновляет кэш конфигурации в памяти после изменения данных
// и уведомляет другие реплики (через onConfigChange).
func (s *Server) reloadCache(ctx context.Context) {
	if s.cache == nil || s.store == nil {
		return
	}
	if err := s.cache.Reload(ctx, s.store); err != nil {
		s.log.Error().Err(err).Msg("reload config cache")
	}
	if s.onConfigChange != nil {
		s.onConfigChange()
	}
}

func (s *Server) requireStore(w http.ResponseWriter) bool {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, api.NewError(api.CodeInternal, "storage not configured"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, e api.ErrorResponse) {
	writeJSON(w, status, e)
}
