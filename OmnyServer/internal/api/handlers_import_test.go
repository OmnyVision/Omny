package api

import (
	"testing"

	"omny.dev/pkg/zabbix"
)

func TestToStoreTemplate(t *testing.T) {
	ir := zabbix.IRTemplate{
		Name:        "Linux by Zabbix agent",
		Description: "Linux template",
		Items: []zabbix.IRItem{
			{
				Name:      "CPU load",
				Key:       "system.cpu.load[all,avg1]",
				Type:      0,
				ValueType: 0,
				Delay:     "60s",
				Preprocessing: []zabbix.IRPreprocessingStep{
					{Type: 0, Params: "2"},
				},
			},
		},
		Triggers: []zabbix.IRTrigger{
			{Description: "High CPU", Expression: "last()>5", Priority: 2},
		},
		Macros: []zabbix.IRMacro{
			{Macro: "{$THRESHOLD}", Value: "5"},
		},
	}

	out := toStoreTemplate(ir)

	if out.Name != "Linux by Zabbix agent" {
		t.Fatalf("name = %q", out.Name)
	}
	if len(out.Items) != 1 || out.Items[0].Key != "system.cpu.load[all,avg1]" {
		t.Fatalf("items = %+v", out.Items)
	}
	if len(out.Items[0].Preprocessing) != 1 || out.Items[0].Preprocessing[0].Type != 0 {
		t.Fatalf("preprocessing = %+v", out.Items[0].Preprocessing)
	}
	if len(out.Triggers) != 1 || out.Triggers[0].Priority != 2 {
		t.Fatalf("triggers = %+v", out.Triggers)
	}
	if len(out.Macros) != 1 || out.Macros[0].Macro != "{$THRESHOLD}" {
		t.Fatalf("macros = %+v", out.Macros)
	}
}
