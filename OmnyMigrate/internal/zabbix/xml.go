package zabbix

import "omny.dev/pkg/zabbix"

// Типы XML-экспорта Zabbix переиспользуются из общего пакета omny.dev/pkg/zabbix.
type Export = zabbix.Export
type Group = zabbix.Group
type Template = zabbix.Template
type Item = zabbix.Item
type PreprocessingStep = zabbix.PreprocessingStep
type Trigger = zabbix.Trigger
type Graph = zabbix.Graph
type GraphItem = zabbix.GraphItem
type GraphItemRef = zabbix.GraphItemRef
type DiscoveryRule = zabbix.DiscoveryRule
type Macro = zabbix.Macro

// ParseFile читает и разбирает файл XML-экспорта Zabbix.
func ParseFile(path string) (*Export, error) { return zabbix.ParseFile(path) }

// Parse разбирает данные XML-экспорта Zabbix.
func Parse(data []byte) (*Export, error) { return zabbix.Parse(data) }
