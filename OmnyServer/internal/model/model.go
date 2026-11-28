package model

import "time"

type Host struct {
	HostID      uint64    `json:"hostid"`
	Name        string    `json:"name"`
	VisibleName string    `json:"visible_name"`
	Status      int       `json:"status"` // 0 — под наблюдением, 1 — не под наблюдением
	Flags       int       `json:"flags"`
	Description string    `json:"description"`
	ProxyID     *uint64   `json:"proxyid,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Item struct {
	ItemID            uint64              `json:"itemid"`
	HostID            uint64              `json:"hostid"`
	Name              string              `json:"name"`
	Key               string              `json:"key"`
	Type              int                 `json:"type"`       // тип элемента (agent, SNMP, HTTP, ...)
	ValueType         int                 `json:"value_type"` // тип значения (float/uint/str/text/log)
	Delay             string              `json:"delay"`
	History           string              `json:"history"`
	Trends            string              `json:"trends"`
	Units             string              `json:"units"`
	Status            int                 `json:"status"` // 0 — включён, 1 — отключён
	Params            map[string]any      `json:"params,omitempty"`
	Headers           map[string]any      `json:"headers,omitempty"`
	AuthRef           string              `json:"auth_ref,omitempty"`
	Timeout           int                 `json:"timeout,omitempty"`
	Retries           int                 `json:"retries,omitempty"`
	ProxyID           *uint64             `json:"proxy_id,omitempty"`
	MasterItemID      *uint64             `json:"master_item_id,omitempty"`
	SecurityProfileID *uint64             `json:"security_profile_id,omitempty"`
	TemplateID        *uint64             `json:"template_id,omitempty"`   // шаблон-владелец (template item)
	Origin            string              `json:"origin,omitempty"`        // имя шаблона, откуда пришёл элемент (effective config)
	Preprocessing     []PreprocessingStep `json:"preprocessing,omitempty"` // цепочка предобработки значения
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
}

// PreprocessingStep — один шаг предобработки значения (совместимо с Zabbix-кодированием).
type PreprocessingStep struct {
	Type   int    `json:"type"`
	Params string `json:"params"`
}

// PreprocessingState — персистентное состояние stateful-шага предобработки.
type PreprocessingState struct {
	LastValue     string `json:"last_value"`
	LastTimestamp int64  `json:"last_timestamp"`
}

// Типы элементов (совместимо с Zabbix).
const (
	ItemTypeAgent       = 0
	ItemTypeSNMP        = 1
	ItemTypeTrapper     = 2
	ItemTypeSimple      = 3
	ItemTypeInternal    = 5
	ItemTypeAgentActive = 7
	ItemTypeHTTP        = 19
	ItemTypeCalculated  = 15
	ItemTypeAggregate   = 16
	ItemTypeDependent   = 18
)

// Типы значений (совместимо с Zabbix).
const (
	ValueTypeFloat = 0
	ValueTypeStr   = 1
	ValueTypeLog   = 2
	ValueTypeUint  = 3
	ValueTypeText  = 4
)

// HistoryValue — собранное значение, готовое к сохранению.
type HistoryValue struct {
	Timestamp  int64  `json:"timestamp,omitempty"`
	ItemID     uint64 `json:"itemid"`
	Clock      int64  `json:"clock"` // секунды эпохи Unix
	NS         int64  `json:"ns"`
	ValueType  int    `json:"value_type"`
	Value      string `json:"value"`
	LogEventID int    `json:"logeventid,omitempty"`
	Severity   int    `json:"severity,omitempty"`
	Source     string `json:"source,omitempty"`
}

// LogEntry — запись лога ВМ.
type LogEntry struct {
	LogID    uint64 `json:"logid,omitempty"`
	HostID   uint64 `json:"hostid"`
	Source   string `json:"source"`
	Clock    int64  `json:"clock"`
	NS       int64  `json:"ns,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

type Trigger struct {
	TriggerID   uint64            `json:"triggerid"`
	Description string            `json:"description"`
	Expression  string            `json:"expression"`
	Priority    int               `json:"priority"`
	Status      int               `json:"status"`
	URL         string            `json:"url"`
	TemplateID  *uint64           `json:"template_id,omitempty"` // шаблон-владелец (template trigger)
	Tags        map[string]string `json:"tags,omitempty"`        // теги (для корреляции событий)
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type Problem struct {
	EventID      uint64  `json:"eventid"`
	ObjectID     uint64  `json:"objectid"` // идентификатор триггера
	Clock        int64   `json:"clock"`
	Severity     int     `json:"severity"`
	Name         string  `json:"name"`
	Acknowledged int     `json:"acknowledged"`
	REventID     *uint64 `json:"r_eventid,omitempty"`
}

// Trend — агрегированное значение за час.
type Trend struct {
	ItemID    uint64  `json:"itemid"`
	Clock     int64   `json:"clock"` // часовая корзина (секунды эпохи)
	Num       int     `json:"num"`
	Min       float64 `json:"min"`
	Avg       float64 `json:"avg"`
	Max       float64 `json:"max"`
	ValueType int     `json:"value_type"` // 0 — float, 3 — unsigned
}

// Template — переиспользуемый шаблон конфигурации.
type Template struct {
	TemplateID  uint64    `json:"templateid"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AutoRegRule — правило авторегистрации для активных агентов.
type AutoRegRule struct {
	AutoRegHostID  uint64  `json:"autoreg_hostid"`
	HostMetadata   string  `json:"host_metadata"`
	HostTemplateID *uint64 `json:"host_templateid,omitempty"`
}

type DiscoveryRule struct {
	DRuleID uint64 `json:"druleid"`
	Name    string `json:"name"`
	IPRange string `json:"iprange"`
	Delay   string `json:"delay"`
	Status  int    `json:"status"`
}

type DiscoveredHost struct {
	DHostID  uint64 `json:"dhostid"`
	DRuleID  uint64 `json:"druleid"`
	IP       string `json:"ip"`
	Status   int    `json:"status"`
	LastUp   int64  `json:"lastup"`
	LastDown int64  `json:"lastdown"`
}

// Dashboard — панель с виджетами.
type Dashboard struct {
	DashboardID uint64    `json:"dashboardid"`
	Name        string    `json:"name"`
	Private     int       `json:"private"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Widget struct {
	WidgetID    uint64         `json:"widgetid"`
	DashboardID uint64         `json:"dashboardid"`
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Config      map[string]any `json:"config"`
}

// Service — ИТ-сервис (для SLA).
type Service struct {
	ServiceID uint64  `json:"serviceid"`
	Name      string  `json:"name"`
	ParentID  *uint64 `json:"parentid,omitempty"`
	Algorithm int     `json:"algorithm"`
	SortOrder int     `json:"sortorder"`
	Status    int     `json:"status"`
}

type User struct {
	UserID   uint64 `json:"userid"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"` // bcrypt-хеш (не сериализуется наружу)
	Role     string `json:"role"`
	Status   int    `json:"status"`
}

type AuditLogEntry struct {
	AuditID      uint64  `json:"auditid"`
	UserID       *uint64 `json:"userid,omitempty"`
	Clock        int64   `json:"clock"`
	Action       string  `json:"action"`
	ResourceType string  `json:"resourcetype"`
	ResourceID   *uint64 `json:"resourceid,omitempty"`
	Details      string  `json:"details"`
}

// Event — событие изменения состояния.
type Event struct {
	EventID  uint64 `json:"eventid"`
	Source   int    `json:"source"`
	Object   int    `json:"object"`
	ObjectID uint64 `json:"objectid"`
	Clock    int64  `json:"clock"`
	Value    int    `json:"value"`
	Name     string `json:"name"`
	Severity int    `json:"severity"`
}

// ItemState — последнее успешное значение элемента.
type ItemState struct {
	ItemID    uint64 `json:"itemid"`
	LastClock int64  `json:"last_clock"`
}

// ItemWithState — элемент + его последнее значение (для расчёта freshness).
type ItemWithState struct {
	ItemID    uint64 `json:"itemid"`
	HostID    uint64 `json:"hostid"`
	Key       string `json:"key"`
	Delay     string `json:"delay"`
	Status    int    `json:"status"`
	LastClock int64  `json:"last_clock"` // 0 — нет данных
}

// HostMonitoring — сводное состояние мониторинга хоста (freshness/availability).
type HostMonitoring struct {
	HostID           uint64 `json:"hostid"`
	Name             string `json:"name"`
	Status           int    `json:"status"`
	LastReceivedAt   int64  `json:"last_received_at"`  // последнее успешное значение (epoch сек), 0 если нет
	ExpectedInterval int64  `json:"expected_interval"` // максимальный delay среди элементов (сек)
	Freshness        string `json:"freshness"`         // fresh | late | stale | never_received | disabled
	FreshnessAge     int64  `json:"freshness_age"`     // возраст последнего значения (сек)
	Availability     string `json:"availability"`      // available | degraded | unavailable | unknown | disabled
	ReceivedMetrics  int    `json:"received_metrics"`  // включённые элементы с данными
	ExpectedMetrics  int    `json:"expected_metrics"`  // все включённые элементы
	MissingMetrics   int    `json:"missing_metrics"`   // expected - received
	StaleMetrics     int    `json:"stale_metrics"`     // включённые элементы с устаревшими данными
}

// HostListItem — хост с агрегированным состоянием для таблицы VMs.
type HostListItem struct {
	Host
	LastReceivedAt   int64    `json:"last_received_at"`
	ExpectedInterval int64    `json:"expected_interval"`
	Freshness        string   `json:"freshness"`
	FreshnessAge     int64    `json:"freshness_age"`
	Availability     string   `json:"availability"`
	ReceivedMetrics  int      `json:"received_metrics"`
	ExpectedMetrics  int      `json:"expected_metrics"`
	MissingMetrics   int      `json:"missing_metrics"`
	StaleMetrics     int      `json:"stale_metrics"`
	ProblemCount     int      `json:"problem_count"`
	CriticalProblems int      `json:"critical_problems"`
	Templates        []string `json:"templates"`
	Groups           []string `json:"groups"`
}

// HostProblemCount — количество открытых проблем по хосту.
type HostProblemCount struct {
	HostID   uint64
	Total    int
	Critical int
}

// FleetSummary — агрегированное состояние всего парка хостов.
type FleetSummary struct {
	GeneratedAt        int64 `json:"generated_at"`
	TotalHosts         int   `json:"total_hosts"`
	FreshHosts         int   `json:"fresh_hosts"`
	LateHosts          int   `json:"late_hosts"`
	StaleHosts         int   `json:"stale_hosts"`
	NeverReceivedHosts int   `json:"never_received_hosts"`
	AvailableHosts     int   `json:"available_hosts"`
	DegradedHosts      int   `json:"degraded_hosts"`
	UnavailableHosts   int   `json:"unavailable_hosts"`
	DisabledHosts      int   `json:"disabled_hosts"`
	OpenProblems       int   `json:"open_problems"`
	LastIngestAt       int64 `json:"last_ingest_at"`
}

// Выбор сборщика по назначению элемента и хоста.
func (it Item) Collector(host Host) uint64 {
	if it.ProxyID != nil {
		return *it.ProxyID
	}
	if host.ProxyID != nil {
		return *host.ProxyID
	}
	return 0
}
