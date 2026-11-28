package model

import "time"

// RetentionPolicy — политика хранения (history/trends/compression/downsampling).
type RetentionPolicy struct {
	PolicyID          uint64    `json:"policyid"`
	Name              string    `json:"name"`
	HistoryDays       int       `json:"history_days"`
	TrendsDays        int       `json:"trends_days"`
	CompressionDays   *int      `json:"compression_days,omitempty"`
	DownsampleEnabled bool      `json:"downsample_enabled"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// RetentionBinding — привязка политики к scope (global|group|item).
type RetentionBinding struct {
	BindingID uint64    `json:"bindingid"`
	PolicyID  uint64    `json:"policyid"`
	ScopeType string    `json:"scope_type"` // global | group | item
	ScopeID   *uint64   `json:"scope_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
