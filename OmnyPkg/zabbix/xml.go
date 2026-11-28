// Package zabbix содержит разбор XML-экспорта Zabbix и преобразование его
// в промежуточное представление (IR) с отчётом о совместимости.
package zabbix

import (
	"encoding/xml"
	"os"
)

// Export — корневой элемент XML-экспорта Zabbix.
type Export struct {
	XMLName   xml.Name   `xml:"zabbix_export"`
	Version   string     `xml:"version"`
	Date      string     `xml:"date"`
	Groups    []Group    `xml:"groups>group"`
	Templates []Template `xml:"templates>template"`
	Triggers  []Trigger  `xml:"triggers>trigger"`
	Graphs    []Graph    `xml:"graphs>graph"`
}

// Group — группа хостов/шаблонов.
type Group struct {
	Name string `xml:"name"`
}

// Template — шаблон Zabbix.
type Template struct {
	UUID           string          `xml:"uuid"`
	Template       string          `xml:"template"`
	Name           string          `xml:"name"`
	Description    string          `xml:"description"`
	Items          []Item          `xml:"items>item"`
	DiscoveryRules []DiscoveryRule `xml:"discovery_rules>discovery_rule"`
	Macros         []Macro         `xml:"macros>macro"`
	Triggers       []Trigger       `xml:"triggers>trigger"`
}

// Item — элемент данных Zabbix.
type Item struct {
	UUID          string              `xml:"uuid"`
	Name          string              `xml:"name"`
	Type          string              `xml:"type"`
	Key           string              `xml:"key"`
	Delay         string              `xml:"delay"`
	History       string              `xml:"history"`
	Trends        string              `xml:"trends"`
	ValueType     string              `xml:"value_type"`
	Units         string              `xml:"units"`
	Description   string              `xml:"description"`
	Preprocessing []PreprocessingStep `xml:"preprocessing>step"`
}

// PreprocessingStep — шаг предобработки Zabbix.
type PreprocessingStep struct {
	Type   string `xml:"type"`
	Params string `xml:"params"`
}

// Trigger — триггер Zabbix.
type Trigger struct {
	UUID        string `xml:"uuid"`
	Name        string `xml:"name"`
	Expression  string `xml:"expression"`
	Priority    string `xml:"priority"`
	Description string `xml:"description"`
	URL         string `xml:"url"`
}

// Graph — график Zabbix.
type Graph struct {
	UUID  string      `xml:"uuid"`
	Name  string      `xml:"name"`
	Items []GraphItem `xml:"graph_items>graph_item"`
}

// GraphItem — элемент графика.
type GraphItem struct {
	Item GraphItemRef `xml:"item"`
}

// GraphItemRef — ссылка на элемент данных в графике.
type GraphItemRef struct {
	Host string `xml:"host"`
	Key  string `xml:"key"`
}

// DiscoveryRule — правило низкоуровневого обнаружения (LLD).
type DiscoveryRule struct {
	UUID           string `xml:"uuid"`
	Name           string `xml:"name"`
	Type           string `xml:"type"`
	Key            string `xml:"key"`
	Delay          string `xml:"delay"`
	ItemPrototypes []Item `xml:"item_prototypes>item_prototype"`
}

// Macro — макрос шаблона.
type Macro struct {
	Macro string `xml:"macro"`
	Value string `xml:"value"`
}

// ParseFile читает и разбирает файл XML-экспорта Zabbix.
func ParseFile(path string) (*Export, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse разбирает данные XML-экспорта Zabbix.
func Parse(data []byte) (*Export, error) {
	var e Export
	if err := xml.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	return &e, nil
}
