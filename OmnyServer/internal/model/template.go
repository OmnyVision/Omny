package model

import "time"

// TemplateVersion — версия шаблона.
type TemplateVersion struct {
	VersionID  uint64         `json:"versionid"`
	TemplateID uint64         `json:"templateid"`
	Version    int            `json:"version"`
	Status     string         `json:"status"` // draft | published | archived
	Config     map[string]any `json:"config"`
	CreatedAt  time.Time      `json:"created_at"`
}

// TemplateMacro — макрос шаблона ({$NAME} → value).
type TemplateMacro struct {
	TemplateMacroID uint64 `json:"templatemacroid"`
	TemplateID      uint64 `json:"templateid"`
	Macro           string `json:"macro"`
	Value           string `json:"value"`
}

// TemplateLink — отношение наследования шаблона (templateid → parent_templateid).
type TemplateLink struct {
	LinkID           uint64 `json:"linkid"`
	TemplateID       uint64 `json:"templateid"`
	ParentTemplateID uint64 `json:"parent_templateid"`
}

// EffectiveMacro — раскрытый макрос с указанием источника.
type EffectiveMacro struct {
	Macro  string `json:"macro"`
	Value  string `json:"value"`
	Origin string `json:"origin"` // имя шаблона, откуда пришло значение
}

// EffectiveConfig — итоговая конфигурация шаблона после наследования.
type EffectiveConfig struct {
	TemplateID uint64           `json:"templateid"`
	Name       string           `json:"name"`
	Parents    []string         `json:"parents"`
	Macros     []EffectiveMacro `json:"macros"`
	Items      []Item           `json:"items"`
	Triggers   []Trigger        `json:"triggers"`
}
