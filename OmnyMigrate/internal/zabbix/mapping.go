package zabbix

import "omny.dev/pkg/zabbix"

// ItemType сопоставляет строковый тип элемента данных Zabbix с числовым типом Omny.
func ItemType(s string) int { return zabbix.ItemType(s) }

// ValueType сопоставляет строковый тип значения Zabbix с числовым типом Omny.
func ValueType(s string) int { return zabbix.ValueType(s) }

// Mapped — JSON-совместимое представление экспорта.
type Mapped struct {
	Version   string           `json:"version"`
	Templates []MappedTemplate `json:"templates"`
	Triggers  []MappedTrigger  `json:"triggers"`
	Graphs    []MappedGraph    `json:"graphs"`
}

type MappedTemplate struct {
	Name           string                `json:"name"`
	Description    string                `json:"description"`
	Items          []MappedItem          `json:"items"`
	DiscoveryRules []MappedDiscoveryRule `json:"discovery_rules"`
	Macros         []Macro               `json:"macros"`
}

type MappedItem struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	Type      int    `json:"type"`
	ValueType int    `json:"value_type"`
	Delay     string `json:"delay"`
	History   string `json:"history"`
	Trends    string `json:"trends"`
	Units     string `json:"units"`
}

type MappedTrigger struct {
	Name       string `json:"name"`
	Expression string `json:"expression"`
	Priority   string `json:"priority"`
}

type MappedGraph struct {
	Name  string   `json:"name"`
	Items []string `json:"items"`
}

type MappedDiscoveryRule struct {
	Name           string       `json:"name"`
	Key            string       `json:"key"`
	Type           int          `json:"type"`
	Delay          string       `json:"delay"`
	ItemPrototypes []MappedItem `json:"item_prototypes"`
}

// Map преобразует экспорт в отображённое представление Mapped.
func Map(e *Export) Mapped {
	m := Mapped{Version: e.Version}

	for _, t := range e.Templates {
		mt := MappedTemplate{Name: t.Name, Description: t.Description, Macros: t.Macros}
		for _, it := range t.Items {
			mt.Items = append(mt.Items, mapItem(it))
		}
		for _, dr := range t.DiscoveryRules {
			mdr := MappedDiscoveryRule{Name: dr.Name, Key: dr.Key, Type: ItemType(dr.Type), Delay: dr.Delay}
			for _, p := range dr.ItemPrototypes {
				mdr.ItemPrototypes = append(mdr.ItemPrototypes, mapItem(p))
			}
			mt.DiscoveryRules = append(mt.DiscoveryRules, mdr)
		}
		m.Templates = append(m.Templates, mt)
	}

	for _, tr := range e.Triggers {
		m.Triggers = append(m.Triggers, MappedTrigger{Name: tr.Name, Expression: tr.Expression, Priority: tr.Priority})
	}

	for _, g := range e.Graphs {
		mg := MappedGraph{Name: g.Name}
		for _, gi := range g.Items {
			mg.Items = append(mg.Items, gi.Item.Host+":"+gi.Item.Key)
		}
		m.Graphs = append(m.Graphs, mg)
	}

	return m
}

func mapItem(it Item) MappedItem {
	return MappedItem{
		Name:      it.Name,
		Key:       it.Key,
		Type:      ItemType(it.Type),
		ValueType: ValueType(it.ValueType),
		Delay:     it.Delay,
		History:   it.History,
		Trends:    it.Trends,
		Units:     it.Units,
	}
}
