package zabbix

import "testing"

const sampleXML = `<?xml version="1.0" encoding="UTF-8"?>
<zabbix_export>
  <version>6.0</version>
  <date>2024-01-01T00:00:00Z</date>
  <templates>
    <template>
      <uuid>t1</uuid>
      <template>Linux by Zabbix agent</template>
      <name>Linux by Zabbix agent</name>
      <description>Linux template</description>
      <items>
        <item>
          <uuid>i1</uuid>
          <name>CPU load</name>
          <type>ZABBIX_PASSIVE</type>
          <key>system.cpu.load[all,avg1]</key>
          <delay>60s</delay>
          <value_type>FLOAT</value_type>
          <preprocessing>
            <step><type>MULTIPLIER</type><params>2</params></step>
          </preprocessing>
        </item>
        <item>
          <uuid>i2</uuid>
          <name>SSH packages</name>
          <type>SSH</type>
          <key>system.sw.packages</key>
          <value_type>TEXT</value_type>
        </item>
      </items>
      <discovery_rules>
        <discovery_rule>
          <uuid>d1</uuid>
          <name>Filesystems</name>
          <type>ZABBIX_PASSIVE</type>
          <key>vfs.fs.discovery</key>
          <delay>1h</delay>
          <item_prototypes>
            <item_prototype>
              <uuid>p1</uuid>
              <name>Free space on {#FSNAME}</name>
              <type>ZABBIX_PASSIVE</type>
              <key>vfs.fs.size[{#FSNAME},free]</key>
              <value_type>UNSIGNED</value_type>
            </item_prototype>
          </item_prototypes>
        </discovery_rule>
      </discovery_rules>
      <macros>
        <macro><macro>{$THRESHOLD}</macro><value>5</value></macro>
      </macros>
      <triggers>
        <trigger>
          <uuid>tr1</uuid>
          <name>High CPU load</name>
          <expression>last(/Linux by Zabbix agent/system.cpu.load[all,avg1])&gt;{$THRESHOLD}</expression>
          <priority>WARNING</priority>
        </trigger>
        <trigger>
          <uuid>tr2</uuid>
          <name>Unknown priority trigger</name>
          <expression>last(/Linux by Zabbix agent/system.cpu.load[all,avg1])&gt;0</expression>
          <priority>WEIRD</priority>
        </trigger>
      </triggers>
    </template>
  </templates>
</zabbix_export>`

func TestBuildIR(t *testing.T) {
	e, err := Parse([]byte(sampleXML))
	if err != nil {
		t.Fatal(err)
	}

	ir, report := BuildIR(e)

	if len(ir.Templates) != 1 {
		t.Fatalf("templates = %d, want 1", len(ir.Templates))
	}
	tmpl := ir.Templates[0]

	// SSH item должен быть пропущен (unsupported type).
	if len(tmpl.Items) != 1 {
		t.Fatalf("items = %d, want 1 (SSH skipped)", len(tmpl.Items))
	}
	if tmpl.Items[0].Key != "system.cpu.load[all,avg1]" {
		t.Fatalf("item key = %q", tmpl.Items[0].Key)
	}
	if len(tmpl.Items[0].Preprocessing) != 1 || tmpl.Items[0].Preprocessing[0].Type != 0 {
		t.Fatalf("preprocessing = %+v", tmpl.Items[0].Preprocessing)
	}

	if len(tmpl.Triggers) != 2 {
		t.Fatalf("triggers = %d, want 2", len(tmpl.Triggers))
	}
	if tmpl.Triggers[0].Priority != 2 {
		t.Fatalf("trigger[0] priority = %d, want 2", tmpl.Triggers[0].Priority)
	}
	// Неизвестный приоритет → fallback 0.
	if tmpl.Triggers[1].Priority != 0 {
		t.Fatalf("trigger[1] priority = %d, want 0", tmpl.Triggers[1].Priority)
	}

	if len(tmpl.DiscoveryRules) != 1 || len(tmpl.DiscoveryRules[0].ItemPrototypes) != 1 {
		t.Fatalf("discovery rules = %+v", tmpl.DiscoveryRules)
	}
	if len(tmpl.Macros) != 1 {
		t.Fatalf("macros = %d, want 1", len(tmpl.Macros))
	}

	// Отчёт: 1 unsupported item (SSH) + 1 warning (unknown priority).
	if len(report.Unsupported) != 2 {
		t.Fatalf("unsupported = %d, want 2: %+v", len(report.Unsupported), report.Unsupported)
	}
	var hasSSH, hasPriority bool
	for _, u := range report.Unsupported {
		if u.Object == "item" && u.Severity == "error" {
			hasSSH = true
		}
		if u.Object == "trigger" && u.Severity == "warning" {
			hasPriority = true
		}
	}
	if !hasSSH || !hasPriority {
		t.Fatalf("expected SSH error and priority warning: %+v", report.Unsupported)
	}
}

func TestPriorityMapping(t *testing.T) {
	cases := map[string]int{
		"NOT_CLASSIFIED": 0,
		"INFO":           1,
		"INFORMATION":    1,
		"WARNING":        2,
		"AVERAGE":        3,
		"HIGH":           4,
		"DISASTER":       5,
		"UNKNOWN":        -1,
	}
	for in, want := range cases {
		if got := Priority(in); got != want {
			t.Errorf("Priority(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestPreprocessingTypeMapping(t *testing.T) {
	cases := map[string]int{
		"MULTIPLIER":         0,
		"JSONPATH":           1,
		"XML_XPATH":          2,
		"TRIM":               3,
		"RTRIM":              3,
		"LTRIM":              3,
		"REGEX":              4,
		"DELTA_VALUE":        5,
		"DELTA_SPEED":        6,
		"JAVASCRIPT":         7,
		"PROMETHEUS_PATTERN": 8,
		"THROTTLING":         9,
		"VALIDATE_RANGE":     10,
		"CSV_TO_JSON":        -1,
	}
	for in, want := range cases {
		if got := PreprocessingType(in); got != want {
			t.Errorf("PreprocessingType(%q) = %d, want %d", in, got, want)
		}
	}
}
