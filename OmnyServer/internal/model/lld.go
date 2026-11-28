package model

import "time"

// LLDRule — правило low-level discovery.
type LLDRule struct {
	LLDRuleID   uint64    `json:"lld_ruleid"`
	HostID      uint64    `json:"hostid"`
	Name        string    `json:"name"`
	Key         string    `json:"key"`
	Type        int       `json:"type"`
	Delay       string    `json:"delay"`
	Status      int       `json:"status"`
	GracePeriod int       `json:"grace_period"` // секунды
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ItemPrototype — прототип элемента данных (содержит {#MACRO}).
type ItemPrototype struct {
	PrototypeID uint64 `json:"prototypeid"`
	LLDRuleID   uint64 `json:"lld_ruleid"`
	Name        string `json:"name"`
	Key         string `json:"key"`
	Type        int    `json:"type"`
	ValueType   int    `json:"value_type"`
	Delay       string `json:"delay"`
	Units       string `json:"units"`
	History     string `json:"history"`
	Trends      string `json:"trends"`
}

// TriggerPrototype — прототип триггера (содержит {#MACRO}).
type TriggerPrototype struct {
	PrototypeID uint64 `json:"prototypeid"`
	LLDRuleID   uint64 `json:"lld_ruleid"`
	Name        string `json:"name"`
	Expression  string `json:"expression"`
	Priority    int    `json:"priority"`
}

// LLDFilter — фильтр объектов по макросу.
type LLDFilter struct {
	FilterID  uint64 `json:"filterid"`
	LLDRuleID uint64 `json:"lld_ruleid"`
	Macro     string `json:"macro"`
	Operator  string `json:"operator"` // matches | not_matches | exists | not_exists
	Pattern   string `json:"pattern"`
}

// LLDOverride — переопределение параметров по условию.
type LLDOverride struct {
	OverrideID uint64         `json:"overrideid"`
	LLDRuleID  uint64         `json:"lld_ruleid"`
	Condition  map[string]any `json:"condition"`
	Operation  map[string]any `json:"operation"`
}

// DiscoveredObject — сгенерированный объект (с origin).
type DiscoveredObject struct {
	ID           uint64            `json:"id"`
	LLDRuleID    uint64            `json:"lld_ruleid"`
	DiscoveryKey string            `json:"discovery_key"`
	MacroValues  map[string]string `json:"macro_values"`
	Generation   int               `json:"generation"`
	FirstSeen    time.Time         `json:"first_seen"`
	LastSeen     time.Time         `json:"last_seen"`
	State        string            `json:"state"` // active | stale | removed
}

// LLDRun — результат одного запуска LLD.
type LLDRun struct {
	RunID      uint64     `json:"runid"`
	LLDRuleID  uint64     `json:"lld_ruleid"`
	Created    int        `json:"created"`
	Updated    int        `json:"updated"`
	Stale      int        `json:"stale"`
	Removed    int        `json:"removed"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}
