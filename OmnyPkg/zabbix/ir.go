package zabbix

// UnsupportedFeature — неподдерживаемая фича, обнаруженная при импорте.
type UnsupportedFeature struct {
	Template string `json:"template,omitempty"` // имя шаблона, к которому относится фича
	Object   string `json:"object"`             // item | trigger | discovery_rule | preprocessing | graph | macro
	Name     string `json:"name"`               // имя объекта
	Field    string `json:"field"`              // поле, которое не поддерживается
	Reason   string `json:"reason"`             // причина
	Severity string `json:"severity"`           // error | warning
	Fallback string `json:"fallback"`           // что сделано вместо (skipped | mapped to ...)
}

// TemplateReport — сводка по одному шаблону в отчёте о совместимости.
type TemplateReport struct {
	Name           string `json:"name"`
	Items          int    `json:"items"`
	Triggers       int    `json:"triggers"`
	DiscoveryRules int    `json:"discovery_rules"`
	Macros         int    `json:"macros"`
}

// CompatibilityReport — отчёт о совместимости импорта.
type CompatibilityReport struct {
	Version     string               `json:"version"`
	Templates   []TemplateReport     `json:"templates"`
	Supported   int                  `json:"supported"`
	Unsupported []UnsupportedFeature `json:"unsupported"`
}

// IR — промежуточное представление экспорта, готовое к импорту в Omny.
type IR struct {
	Templates []IRTemplate `json:"templates"`
}

// IRTemplate — шаблон в промежуточном представлении.
type IRTemplate struct {
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Items          []IRItem          `json:"items"`
	Triggers       []IRTrigger       `json:"triggers"`
	DiscoveryRules []IRDiscoveryRule `json:"discovery_rules"`
	Macros         []IRMacro         `json:"macros"`
}

// IRItem — элемент данных в промежуточном представлении.
type IRItem struct {
	Name          string                `json:"name"`
	Key           string                `json:"key"`
	Type          int                   `json:"type"`
	ValueType     int                   `json:"value_type"`
	Delay         string                `json:"delay"`
	History       string                `json:"history"`
	Trends        string                `json:"trends"`
	Units         string                `json:"units"`
	Preprocessing []IRPreprocessingStep `json:"preprocessing,omitempty"`
}

// IRPreprocessingStep — шаг предобработки в промежуточном представлении.
type IRPreprocessingStep struct {
	Type   int    `json:"type"`
	Params string `json:"params"`
}

// IRTrigger — триггер в промежуточном представлении.
type IRTrigger struct {
	Description string `json:"description"`
	Expression  string `json:"expression"`
	Priority    int    `json:"priority"`
}

// IRDiscoveryRule — правило LLD в промежуточном представлении.
type IRDiscoveryRule struct {
	Name           string   `json:"name"`
	Key            string   `json:"key"`
	Type           int      `json:"type"`
	Delay          string   `json:"delay"`
	ItemPrototypes []IRItem `json:"item_prototypes"`
}

// IRMacro — макрос в промежуточном представлении.
type IRMacro struct {
	Macro string `json:"macro"`
	Value string `json:"value"`
}

// ForTemplate возвращает отчёт о совместимости, отфильтрованный по одному шаблону.
func (r CompatibilityReport) ForTemplate(name string) CompatibilityReport {
	out := CompatibilityReport{Version: r.Version}
	for _, t := range r.Templates {
		if t.Name == name {
			out.Templates = append(out.Templates, t)
			out.Supported += t.Items + t.Triggers + t.DiscoveryRules + t.Macros
		}
	}
	for _, u := range r.Unsupported {
		if u.Template == name {
			out.Unsupported = append(out.Unsupported, u)
		}
	}
	return out
}

// BuildIR строит промежуточное представление из экспорта и заполняет
// отчёт о совместимости (supported/unsupported).
func BuildIR(e *Export) (IR, CompatibilityReport) {
	ir := IR{}
	report := CompatibilityReport{Version: e.Version}

	for _, t := range e.Templates {
		it := IRTemplate{Name: t.Name, Description: t.Description}
		tr := TemplateReport{Name: t.Name}

		for _, item := range t.Items {
			mapped, feats := mapItem(t.Name, item)
			if mapped != nil {
				it.Items = append(it.Items, *mapped)
				tr.Items++
			}
			report.Unsupported = append(report.Unsupported, feats...)
		}

		for _, trig := range t.Triggers {
			mapped, feats := mapTrigger(t.Name, trig)
			if mapped != nil {
				it.Triggers = append(it.Triggers, *mapped)
				tr.Triggers++
			}
			report.Unsupported = append(report.Unsupported, feats...)
		}

		for _, dr := range t.DiscoveryRules {
			mapped, feats := mapDiscoveryRule(t.Name, dr)
			if mapped != nil {
				it.DiscoveryRules = append(it.DiscoveryRules, *mapped)
				tr.DiscoveryRules++
			}
			report.Unsupported = append(report.Unsupported, feats...)
		}

		for _, m := range t.Macros {
			it.Macros = append(it.Macros, IRMacro{Macro: m.Macro, Value: m.Value})
			tr.Macros++
		}

		ir.Templates = append(ir.Templates, it)
		report.Templates = append(report.Templates, tr)
	}

	for _, tr := range report.Templates {
		report.Supported += tr.Items + tr.Triggers + tr.DiscoveryRules + tr.Macros
	}

	return ir, report
}

func mapItem(tmplName string, item Item) (*IRItem, []UnsupportedFeature) {
	var feats []UnsupportedFeature

	typ := ItemType(item.Type)
	if typ == -1 {
		feats = append(feats, UnsupportedFeature{
			Template: tmplName,
			Object:   "item",
			Name:     item.Name,
			Field:    "type",
			Reason:   "unsupported item type " + item.Type,
			Severity: "error",
			Fallback: "skipped",
		})
		return nil, feats
	}

	vt := ValueType(item.ValueType)
	if vt == -1 {
		feats = append(feats, UnsupportedFeature{
			Template: tmplName,
			Object:   "item",
			Name:     item.Name,
			Field:    "value_type",
			Reason:   "unsupported value type " + item.ValueType,
			Severity: "error",
			Fallback: "skipped",
		})
		return nil, feats
	}

	out := &IRItem{
		Name:      item.Name,
		Key:       item.Key,
		Type:      typ,
		ValueType: vt,
		Delay:     item.Delay,
		History:   item.History,
		Trends:    item.Trends,
		Units:     item.Units,
	}

	for _, p := range item.Preprocessing {
		pt := PreprocessingType(p.Type)
		if pt == -1 {
			feats = append(feats, UnsupportedFeature{
				Template: tmplName,
				Object:   "preprocessing",
				Name:     item.Name,
				Field:    "type",
				Reason:   "unsupported preprocessing " + p.Type,
				Severity: "warning",
				Fallback: "skipped",
			})
			continue
		}
		out.Preprocessing = append(out.Preprocessing, IRPreprocessingStep{Type: pt, Params: p.Params})
	}

	return out, feats
}

func mapTrigger(tmplName string, trig Trigger) (*IRTrigger, []UnsupportedFeature) {
	var feats []UnsupportedFeature

	pr := Priority(trig.Priority)
	if pr == -1 {
		feats = append(feats, UnsupportedFeature{
			Template: tmplName,
			Object:   "trigger",
			Name:     trig.Name,
			Field:    "priority",
			Reason:   "unknown priority " + trig.Priority,
			Severity: "warning",
			Fallback: "mapped to not_classified",
		})
		pr = 0
	}

	return &IRTrigger{Description: trig.Name, Expression: trig.Expression, Priority: pr}, feats
}

func mapDiscoveryRule(tmplName string, dr DiscoveryRule) (*IRDiscoveryRule, []UnsupportedFeature) {
	var feats []UnsupportedFeature

	typ := ItemType(dr.Type)
	if typ == -1 {
		feats = append(feats, UnsupportedFeature{
			Template: tmplName,
			Object:   "discovery_rule",
			Name:     dr.Name,
			Field:    "type",
			Reason:   "unsupported type " + dr.Type,
			Severity: "error",
			Fallback: "skipped",
		})
		return nil, feats
	}

	out := &IRDiscoveryRule{Name: dr.Name, Key: dr.Key, Type: typ, Delay: dr.Delay}
	for _, p := range dr.ItemPrototypes {
		mapped, pfeats := mapItem(tmplName, p)
		if mapped != nil {
			out.ItemPrototypes = append(out.ItemPrototypes, *mapped)
		}
		feats = append(feats, pfeats...)
	}

	return out, feats
}
