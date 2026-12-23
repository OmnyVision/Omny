package store

import (
	"context"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
)

// Store — слой хранения конфигурации и истории.
type Store interface {
	Ping(ctx context.Context) error
	Close()
	DBStats(ctx context.Context) ([]DBStat, error)

	// Hosts
	ListHosts(ctx context.Context) ([]model.Host, error)
	ListHostsPage(ctx context.Context, limit, offset int) ([]model.Host, error)
	CountHosts(ctx context.Context) (int64, error)
	GetHost(ctx context.Context, id uint64) (model.Host, error)
	CreateHost(ctx context.Context, h model.Host) (model.Host, error)
	UpdateHost(ctx context.Context, h model.Host) error
	DeleteHost(ctx context.Context, id uint64) error
	ListGroupNamesByHost(ctx context.Context) (map[uint64][]string, error)

	// Items
	ListItems(ctx context.Context) ([]model.Item, error)
	ListItemsPage(ctx context.Context, limit, offset int) ([]model.Item, error)
	CountItems(ctx context.Context) (int64, error)
	ListItemsByHost(ctx context.Context, hostID uint64) ([]model.Item, error)
	ListItemsByTemplate(ctx context.Context, templateID uint64) ([]model.Item, error)
	GetItem(ctx context.Context, id uint64) (model.Item, error)
	CreateItem(ctx context.Context, it model.Item) (model.Item, error)
	UpdateItem(ctx context.Context, it model.Item) error
	DeleteItem(ctx context.Context, id uint64) error

	// History
	CommitSamples(ctx context.Context, samples []Sample) ([]Outcome, error)
	ImportDestination(context.Context) (string, error)
	HistorySummary(ctx context.Context, item uint64, from, till int64) (api.HistorySummary, error)
	InsertHistory(ctx context.Context, values []model.HistoryValue) error
	QueryHistory(ctx context.Context, itemIDs []uint64, from, till int64) ([]model.HistoryValue, error)
	GetLatestValue(ctx context.Context, itemID uint64) (string, error)

	// VM logs

	// Triggers
	ListTriggers(ctx context.Context) ([]model.Trigger, error)
	GetTrigger(ctx context.Context, id uint64) (model.Trigger, error)
	CreateTrigger(ctx context.Context, t model.Trigger) (model.Trigger, error)
	UpdateTrigger(ctx context.Context, t model.Trigger) error
	DeleteTrigger(ctx context.Context, id uint64) error
	ListTriggersByItem(ctx context.Context, itemID uint64) ([]model.Trigger, error)
	ListTriggersByTemplate(ctx context.Context, templateID uint64) ([]model.Trigger, error)
	GetTriggerTags(ctx context.Context, triggerID uint64) (map[string]string, error)
	GetHostIDByTrigger(ctx context.Context, triggerID uint64) (uint64, error)
	AddTriggerFunction(ctx context.Context, triggerID, itemID uint64, name string) error

	// Problems / Events
	ListProblems(ctx context.Context) ([]model.Problem, error)
	CreateProblem(ctx context.Context, p model.Problem) (model.Problem, error)
	RecoverProblem(ctx context.Context, triggerID uint64, clock int64) (bool, error)
	CloseProblem(ctx context.Context, triggerID uint64, clock int64) error
	HasOpenProblem(ctx context.Context, triggerID uint64) (bool, error)
	AckProblem(ctx context.Context, eventID uint64) error
	GetOpenProblemByObject(ctx context.Context, objectID uint64) (model.Problem, error)
	UpdateProblemSeverityByEvent(ctx context.Context, eventID uint64, severity int) error
	ListEvents(ctx context.Context) ([]model.Event, error)

	// Trends
	PlanTrendHours(context.Context, int64, bool) error
	ProcessTrendJob(context.Context, int64, bool) (bool, error)
	QueryTrends(ctx context.Context, itemIDs []uint64, from, till int64) ([]model.Trend, error)

	// Templates
	ListTemplates(ctx context.Context) ([]model.Template, error)
	GetTemplate(ctx context.Context, id uint64) (model.Template, error)
	CreateTemplate(ctx context.Context, t model.Template) (model.Template, error)
	DeleteTemplate(ctx context.Context, id uint64) error

	// Template import (XML)
	ImportTemplate(ctx context.Context, in ImportTemplate) (ImportResult, error)
	SaveTemplateImportReport(ctx context.Context, templateID uint64, report []byte) error
	GetTemplateImportReport(ctx context.Context, templateID uint64) ([]byte, error)

	// Template materialization (link template -> host items)
	MaterializeTemplateItems(ctx context.Context, hostID, templateID uint64, items []model.Item) (int, error)
	RemoveTemplateItems(ctx context.Context, hostID, templateID uint64) (int, error)
	LinkTemplate(ctx context.Context, hostID, templateID uint64) error
	UnlinkTemplate(ctx context.Context, hostID, templateID uint64) error
	ListHostTemplates(ctx context.Context, hostID uint64) ([]model.Template, error)
	ListTemplateNamesByHost(ctx context.Context) (map[uint64][]string, error)

	// Template versions / macros / inheritance
	ListTemplateVersions(ctx context.Context, templateID uint64) ([]model.TemplateVersion, error)
	GetTemplateVersion(ctx context.Context, templateID uint64, version int) (model.TemplateVersion, error)
	GetPublishedTemplateVersion(ctx context.Context, templateID uint64) (model.TemplateVersion, error)
	CreateTemplateVersion(ctx context.Context, v model.TemplateVersion) (model.TemplateVersion, error)
	UpdateTemplateVersionStatus(ctx context.Context, templateID uint64, version int, status string) error
	ArchiveTemplateVersions(ctx context.Context, templateID uint64, exceptVersion int) error

	ListTemplateMacros(ctx context.Context, templateID uint64) ([]model.TemplateMacro, error)
	SetTemplateMacro(ctx context.Context, templateID uint64, macro, value string) error
	DeleteTemplateMacro(ctx context.Context, templateID uint64, macro string) error

	ListTemplateLinks(ctx context.Context, templateID uint64) ([]model.TemplateLink, error)
	LinkParentTemplate(ctx context.Context, templateID, parentTemplateID uint64) error
	UnlinkParentTemplate(ctx context.Context, templateID, parentTemplateID uint64) error
	ListTemplateChildren(ctx context.Context, parentTemplateID uint64) ([]model.TemplateLink, error)

	// Auto-registration
	ListAutoRegRules(ctx context.Context) ([]model.AutoRegRule, error)
	CreateAutoRegRule(ctx context.Context, r model.AutoRegRule) (model.AutoRegRule, error)

	// Network discovery
	ListDiscoveryRules(ctx context.Context) ([]model.DiscoveryRule, error)
	CreateDiscoveryRule(ctx context.Context, r model.DiscoveryRule) (model.DiscoveryRule, error)
	UpsertDiscoveredHost(ctx context.Context, druleID uint64, ip string, up bool) error
	ListDiscoveredHosts(ctx context.Context) ([]model.DiscoveredHost, error)

	// Low-level discovery (LLD)
	ListLLDRules(ctx context.Context) ([]model.LLDRule, error)
	GetLLDRule(ctx context.Context, id uint64) (model.LLDRule, error)
	CreateLLDRule(ctx context.Context, r model.LLDRule) (model.LLDRule, error)
	UpdateLLDRule(ctx context.Context, r model.LLDRule) error
	DeleteLLDRule(ctx context.Context, id uint64) error
	ListItemPrototypes(ctx context.Context, ruleID uint64) ([]model.ItemPrototype, error)
	CreateItemPrototype(ctx context.Context, it model.ItemPrototype) (model.ItemPrototype, error)
	DeleteItemPrototype(ctx context.Context, id uint64) error
	ListTriggerPrototypes(ctx context.Context, ruleID uint64) ([]model.TriggerPrototype, error)
	CreateTriggerPrototype(ctx context.Context, t model.TriggerPrototype) (model.TriggerPrototype, error)
	DeleteTriggerPrototype(ctx context.Context, id uint64) error
	ListLLDFilters(ctx context.Context, ruleID uint64) ([]model.LLDFilter, error)
	CreateLLDFilter(ctx context.Context, f model.LLDFilter) (model.LLDFilter, error)
	DeleteLLDFilter(ctx context.Context, id uint64) error
	ListLLDOverrides(ctx context.Context, ruleID uint64) ([]model.LLDOverride, error)
	CreateLLDOverride(ctx context.Context, o model.LLDOverride) (model.LLDOverride, error)
	DeleteLLDOverride(ctx context.Context, id uint64) error
	ListDiscoveredObjects(ctx context.Context, ruleID uint64) ([]model.DiscoveredObject, error)
	UpsertDiscoveredObject(ctx context.Context, o model.DiscoveredObject) (model.DiscoveredObject, error)
	UpdateDiscoveredObjectState(ctx context.Context, id uint64, state string) error
	CreateLLDRun(ctx context.Context, r model.LLDRun) (model.LLDRun, error)
	ListLLDRuns(ctx context.Context, ruleID uint64) ([]model.LLDRun, error)

	// Dashboards
	ListDashboards(ctx context.Context) ([]model.Dashboard, error)
	CreateDashboard(ctx context.Context, d model.Dashboard) (model.Dashboard, error)
	ListWidgets(ctx context.Context, dashboardID uint64) ([]model.Widget, error)
	CreateWidget(ctx context.Context, w model.Widget) (model.Widget, error)

	// Services
	ListServices(ctx context.Context) ([]model.Service, error)
	CreateService(ctx context.Context, s model.Service) (model.Service, error)

	// Users / Audit
	CreateUser(ctx context.Context, u model.User) (model.User, error)
	CreateFirstUser(ctx context.Context, u model.User) (model.User, error)
	GetUserByUsername(ctx context.Context, username string) (model.User, error)
	ListUsers(ctx context.Context) ([]model.User, error)
	AddAuditLog(ctx context.Context, e model.AuditLogEntry) error
	ListAuditLog(ctx context.Context) ([]model.AuditLogEntry, error)

	// Advisory locks (идемпотентность фоновых задач)
	TryAdvisoryLock(ctx context.Context, key int64) (bool, error)
	UnlockAdvisoryLock(ctx context.Context, key int64) error

	// Worker leases (шардирование опроса)
	AcquireWorkerLease(ctx context.Context, workerID string, ttlSeconds int64) (string, bool, error)
	RenewWorkerLease(ctx context.Context, workerID, token string, ttlSeconds int64) (bool, error)
	ListWorkerLeases(ctx context.Context) ([]WorkerLease, error)
	ListActiveWorkerIDs(ctx context.Context) ([]string, error)

	// Housekeeping
	CleanupEvents(ctx context.Context, before int64) error
	CleanupAuditLog(ctx context.Context, before int64) error
	CleanupClosedProblems(ctx context.Context, before int64) error

	// Preprocessing state (stateful steps: delta/delta_per_second/throttling)
	GetPreprocessingState(ctx context.Context, itemID uint64, key string) (model.PreprocessingState, error)
	SetPreprocessingState(ctx context.Context, itemID uint64, key string, s model.PreprocessingState) error

	// Monitoring state (freshness/availability)
	UpsertItemStates(ctx context.Context, states []model.ItemState) error
	ListItemsWithState(ctx context.Context) ([]model.ItemWithState, error)
	CountOpenProblems(ctx context.Context) (int, error)
	ListHostProblemCounts(ctx context.Context) (map[uint64]model.HostProblemCount, error)

	// Alerting
	ListMediaTypes(ctx context.Context) ([]model.MediaType, error)
	GetMediaType(ctx context.Context, id uint64) (model.MediaType, error)
	CreateMediaType(ctx context.Context, m model.MediaType) (model.MediaType, error)
	UpdateMediaType(ctx context.Context, m model.MediaType) error
	DeleteMediaType(ctx context.Context, id uint64) error

	ListActions(ctx context.Context) ([]model.Action, error)
	GetAction(ctx context.Context, id uint64) (model.Action, error)
	CreateAction(ctx context.Context, a model.Action) (model.Action, error)
	UpdateAction(ctx context.Context, a model.Action) error
	DeleteAction(ctx context.Context, id uint64) error
	ListActionConditions(ctx context.Context, actionID uint64) ([]model.ActionCondition, error)
	ListActionOperations(ctx context.Context, actionID uint64) ([]model.ActionOperation, error)
	AddActionCondition(ctx context.Context, c model.ActionCondition) (model.ActionCondition, error)
	AddActionOperation(ctx context.Context, o model.ActionOperation) (model.ActionOperation, error)

	CreateAlert(ctx context.Context, a model.Alert) (model.Alert, error)
	AlertExistsByDedupeKey(ctx context.Context, dedupeKey string) (bool, error)
	ListAlerts(ctx context.Context) ([]model.Alert, error)
	GetAlert(ctx context.Context, id uint64) (model.Alert, error)
	UpdateAlert(ctx context.Context, a model.Alert) error
	ListPendingAlerts(ctx context.Context, limit int) ([]model.Alert, error)
	CreateAlertDelivery(ctx context.Context, d model.AlertDelivery) (model.AlertDelivery, error)
	ListAlertDeliveries(ctx context.Context, alertID uint64) ([]model.AlertDelivery, error)

	ListTimePeriods(ctx context.Context) ([]model.TimePeriod, error)
	GetTimePeriod(ctx context.Context, id uint64) (model.TimePeriod, error)
	CreateTimePeriod(ctx context.Context, t model.TimePeriod) (model.TimePeriod, error)
	UpdateTimePeriod(ctx context.Context, t model.TimePeriod) error
	DeleteTimePeriod(ctx context.Context, id uint64) error

	ListMaintenanceWindows(ctx context.Context) ([]model.MaintenanceWindow, error)
	CreateMaintenanceWindow(ctx context.Context, m model.MaintenanceWindow) (model.MaintenanceWindow, error)
	UpdateMaintenanceWindow(ctx context.Context, m model.MaintenanceWindow) error
	DeleteMaintenanceWindow(ctx context.Context, id uint64) error
	ListActiveMaintenanceWindows(ctx context.Context) ([]model.MaintenanceWindow, error)

	ListEventSuppressions(ctx context.Context) ([]model.EventSuppression, error)
	GetEventSuppression(ctx context.Context, id uint64) (model.EventSuppression, error)
	CreateEventSuppression(ctx context.Context, s model.EventSuppression) (model.EventSuppression, error)
	UpdateEventSuppression(ctx context.Context, s model.EventSuppression) error
	DeleteEventSuppression(ctx context.Context, id uint64) error

	ListEventCorrelations(ctx context.Context) ([]model.EventCorrelation, error)
	GetEventCorrelation(ctx context.Context, id uint64) (model.EventCorrelation, error)
	CreateEventCorrelation(ctx context.Context, c model.EventCorrelation) (model.EventCorrelation, error)
	UpdateEventCorrelation(ctx context.Context, c model.EventCorrelation) error
	DeleteEventCorrelation(ctx context.Context, id uint64) error
	FindCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string) (uint64, error)
	RecordCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string, rootEventID uint64) error
	RecordCorrelationLink(ctx context.Context, correlationID, rootEventID, childEventID uint64) error
	ListCorrelationLinks(ctx context.Context, eventID uint64) ([]model.EventCorrelationLink, error)

	ListEscalations(ctx context.Context) ([]model.Escalation, error)
	GetEscalation(ctx context.Context, id uint64) (model.Escalation, error)
	CreateEscalation(ctx context.Context, e model.Escalation) (model.Escalation, error)
	UpdateEscalation(ctx context.Context, e model.Escalation) error
	DeleteEscalation(ctx context.Context, id uint64) error
	ListEscalationSteps(ctx context.Context, escalationID uint64) ([]model.EscalationStep, error)
	AddEscalationStep(ctx context.Context, s model.EscalationStep) (model.EscalationStep, error)
	EscalationProgress(ctx context.Context, alertID uint64, step int) (uint64, [][]byte, error)
	ConfirmEscalationRecipient(ctx context.Context, alertID uint64, step int, previous uint64, recipient []byte) error
	SetEscalationSeverity(ctx context.Context, eventID uint64, severity int) (bool, error)
	UnfinishedEscalationSteps(ctx context.Context, alertID uint64) ([]int, error)
	HasEscalationStepDelivered(ctx context.Context, alertID uint64, step int) (bool, error)
	LastEscalationStepDeliveredAt(ctx context.Context, alertID uint64, step int) (int64, error)
	ListActiveAlertsByObject(ctx context.Context, objectID uint64) ([]model.Alert, error)
	CheckOpeningAlert(ctx context.Context, id, event uint64) (bool, error)
	MarkAlertRecovered(ctx context.Context, alertID uint64) error

	ListNotificationTemplates(ctx context.Context) ([]model.NotificationTemplate, error)
	CreateNotificationTemplate(ctx context.Context, t model.NotificationTemplate) (model.NotificationTemplate, error)
	DeleteNotificationTemplate(ctx context.Context, id uint64) error

	ListUserMedia(ctx context.Context, userID uint64) ([]model.UserMedia, error)
	CreateUserMedia(ctx context.Context, u model.UserMedia) (model.UserMedia, error)
	DeleteUserMedia(ctx context.Context, id uint64) error

	ListEventTags(ctx context.Context, eventID uint64) ([]model.EventTag, error)
	CreateEventTag(ctx context.Context, t model.EventTag) (model.EventTag, error)

	// Retention policies / bindings
	ListRetentionPolicies(ctx context.Context) ([]model.RetentionPolicy, error)
	GetRetentionPolicy(ctx context.Context, id uint64) (model.RetentionPolicy, error)
	CreateRetentionPolicy(ctx context.Context, p model.RetentionPolicy) (model.RetentionPolicy, error)
	UpdateRetentionPolicy(ctx context.Context, p model.RetentionPolicy) error
	DeleteRetentionPolicy(ctx context.Context, id uint64) error
	ListRetentionBindings(ctx context.Context) ([]model.RetentionBinding, error)
	SetRetentionBinding(ctx context.Context, b model.RetentionBinding) (model.RetentionBinding, error)
	DeleteRetentionBinding(ctx context.Context, id uint64) error
	ListItemIDsByGroup(ctx context.Context, groupID uint64) ([]uint64, error)
	ListItemGroupIDs(ctx context.Context) (map[uint64][]uint64, error)
	DeleteHistoryOlderThan(ctx context.Context, itemIDs []uint64, historyCutoff, trendsCutoff int64) error
	DownsamplingEnabled(ctx context.Context) (bool, error)
}
