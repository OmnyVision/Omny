package model

import "time"

// MediaType — канал уведомлений (webhook, smtp, script).
type MediaType struct {
	MediaTypeID uint64         `json:"mediatypeid"`
	Name        string         `json:"name"`
	Type        string         `json:"type"` // webhook | smtp | script
	Config      map[string]any `json:"config"`
	Status      int            `json:"status"`
	CreatedBy   *uint64        `json:"created_by,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// Action — правило автоматического действия с условиями и операциями.
type Action struct {
	ActionID     uint64    `json:"actionid"`
	Name         string    `json:"name"`
	Status       int       `json:"status"`
	EscPeriod    string    `json:"esc_period"`
	EscalationID *uint64   `json:"escalation_id,omitempty"`
	CreatedBy    *uint64   `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ActionCondition — условие срабатывания действия.
type ActionCondition struct {
	ConditionID   uint64 `json:"conditionid"`
	ActionID      uint64 `json:"actionid"`
	ConditionType int    `json:"conditiontype"`
	Operator      int    `json:"operator"`
	Value         string `json:"value"`
}

// ActionOperation — операция действия (notify | recovery).
type ActionOperation struct {
	OperationID   uint64   `json:"operationid"`
	ActionID      uint64   `json:"actionid"`
	OperationType int      `json:"operationtype"`
	OpType        string   `json:"op_type"` // notify | recovery
	MediaTypeID   *uint64  `json:"mediatypeid,omitempty"`
	UserID        *uint64  `json:"userid,omitempty"`
	SendTo        []string `json:"send_to,omitempty"`
	Subject       string   `json:"subject"`
	Message       string   `json:"message"`
	CloseProblem  bool     `json:"close_problem"`
	AckProblem    bool     `json:"ack_problem"`
	SetSeverity   *int     `json:"set_severity,omitempty"`

	RecipientRequired bool `json:"-"`
}

// UserMedia — привязка пользователя к каналу уведомлений.
type UserMedia struct {
	UserMediaID uint64 `json:"usermediaid"`
	UserID      uint64 `json:"userid"`
	MediaTypeID uint64 `json:"mediatypeid"`
	SendTo      string `json:"sendto"`
	Active      int    `json:"active"`
	Severity    int    `json:"severity"`
	Period      string `json:"period"`
}

// Alert — экземпляр уведомления по событию.
type Alert struct {
	AlertID        uint64    `json:"alertid"`
	EventID        uint64    `json:"eventid"`
	ActionID       uint64    `json:"actionid"`
	MediaTypeID    *uint64   `json:"mediatypeid,omitempty"`
	UserID         *uint64   `json:"userid,omitempty"`
	EscalationID   *uint64   `json:"escalation_id,omitempty"`
	Status         int       `json:"status"` // 0 pending, 1 sent, 2 failed, 3 recovered
	Retries        int       `json:"retries"`
	NextAttemptAt  int64     `json:"next_attempt_at"`
	LastError      string    `json:"last_error"`
	SentAt         int64     `json:"sent_at"`
	DedupeKey      string    `json:"dedupe_key"`
	IdempotencyKey string    `json:"idempotency_key"`
	Subject        string    `json:"subject"`
	Message        string    `json:"message"`
	CreatedAt      time.Time `json:"created_at"`

	RecipientRequired bool `json:"-"`
}

// AlertDelivery — попытка доставки уведомления.
type AlertDelivery struct {
	DeliveryID     uint64    `json:"deliveryid"`
	AlertID        uint64    `json:"alertid"`
	Attempt        int       `json:"attempt"`
	Status         int       `json:"status"`
	Error          string    `json:"error"`
	SentAt         int64     `json:"sent_at"`
	EscalationStep int       `json:"escalation_step,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// TimePeriod — расписание (для эскалаций и maintenance).
type TimePeriod struct {
	TimePeriodID uint64         `json:"timeperiodid"`
	Name         string         `json:"name"`
	Config       map[string]any `json:"config"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// MaintenanceWindow — окно обслуживания.
type MaintenanceWindow struct {
	MaintenanceID uint64    `json:"maintenanceid"`
	Name          string    `json:"name"`
	ActiveSince   int64     `json:"active_since"`
	ActiveTill    int64     `json:"active_till"`
	TimePeriodID  *uint64   `json:"timeperiodid,omitempty"`
	Status        int       `json:"status"`
	CreatedBy     *uint64   `json:"created_by,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// EventSuppression — правило подавления событий.
type EventSuppression struct {
	SuppressionID uint64         `json:"suppressionid"`
	Name          string         `json:"name"`
	Conditions    map[string]any `json:"conditions"`
	ItemID        *uint64        `json:"item_id,omitempty"`
	HostID        *uint64        `json:"host_id,omitempty"`
	TriggerID     *uint64        `json:"trigger_id,omitempty"`
	TagKey        *string        `json:"tag_key,omitempty"`
	TagValue      *string        `json:"tag_value,omitempty"`
	ActiveUntil   int64          `json:"active_until"`
	Status        int            `json:"status"`
	CreatedBy     *uint64        `json:"created_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// EventCorrelation — правило корреляции событий.
type EventCorrelation struct {
	CorrelationID uint64         `json:"correlationid"`
	Name          string         `json:"name"`
	Conditions    map[string]any `json:"conditions"`
	Operations    map[string]any `json:"operations"`
	GroupBy       string         `json:"group_by"` // tag | host | trigger
	GroupKey      string         `json:"group_key"`
	Action        string         `json:"action"` // link | suppress
	Status        int            `json:"status"`
	CreatedBy     *uint64        `json:"created_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// CorrelationResult — результат корреляции события.
type CorrelationResult struct {
	IsRoot      bool    `json:"is_root"`
	RootEventID *uint64 `json:"root_eventid,omitempty"`
	Linked      bool    `json:"linked"`
	Suppressed  bool    `json:"suppressed"`
}

// EventCorrelationLink — связь root -> child события.
type EventCorrelationLink struct {
	LinkID        uint64    `json:"linkid"`
	CorrelationID uint64    `json:"correlationid"`
	RootEventID   uint64    `json:"root_eventid"`
	ChildEventID  uint64    `json:"child_eventid"`
	CreatedAt     time.Time `json:"created_at"`
}

// TimePeriodEntry — запись расписания (день недели + интервал времени).
type TimePeriodEntry struct {
	DayOfWeek int    `json:"day_of_week"` // -1 = все дни, 0=Вс .. 6=Сб
	StartTime string `json:"start"`       // "09:00"
	EndTime   string `json:"end"`         // "18:00"
}

// Escalation — схема эскалации.
type Escalation struct {
	EscalationID   uint64    `json:"escalationid"`
	Name           string    `json:"name"`
	Status         int       `json:"status"`
	RepeatInterval int       `json:"repeat_interval"` // сек, повтор последнего шага
	CreatedBy      *uint64   `json:"created_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// EscalationStep — шаг эскалации.
type EscalationStep struct {
	StepID        uint64   `json:"stepid"`
	EscalationID  uint64   `json:"escalationid"`
	Step          int      `json:"step"`
	Delay         string   `json:"delay"`
	DelaySeconds  int      `json:"delay_seconds"`
	OperationType int      `json:"operationtype"`
	MediaTypeID   *uint64  `json:"mediatypeid,omitempty"`
	UserID        *uint64  `json:"userid,omitempty"`
	SendTo        []string `json:"send_to,omitempty"`
	Severity      *int     `json:"severity,omitempty"`
	Subject       string   `json:"subject"`
	Message       string   `json:"message"`
}

// NotificationTemplate — шаблон сообщения.
type NotificationTemplate struct {
	TemplateID  uint64    `json:"templateid"`
	Name        string    `json:"name"`
	MediaTypeID *uint64   `json:"mediatypeid,omitempty"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// EventTag — тег события.
type EventTag struct {
	EventTagID uint64 `json:"eventtagid"`
	EventID    uint64 `json:"eventid"`
	Tag        string `json:"tag"`
	Value      string `json:"value"`
}
