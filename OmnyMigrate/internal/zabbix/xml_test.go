package zabbix

import "testing"

const sampleXML = `<?xml version="1.0" encoding="UTF-8"?>
<zabbix_export>
  <version>6.0</version>
  <date>2024-01-01T00:00:00Z</date>
  <groups>
    <group><uuid>u1</uuid><name>Templates</name></group>
  </groups>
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
          <history>90d</history>
          <trends>365d</trends>
          <value_type>FLOAT</value_type>
        </item>
        <item>
          <uuid>i2</uuid>
          <name>Available memory</name>
          <type>ZABBIX_PASSIVE</type>
          <key>vm.memory.size[available]</key>
          <delay>60s</delay>
          <value_type>UNSIGNED</value_type>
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
    </template>
  </templates>
  <triggers>
    <trigger>
      <uuid>tr1</uuid>
      <name>High CPU load</name>
      <expression>last(/Linux by Zabbix agent/system.cpu.load[all,avg1])&gt;{$THRESHOLD}</expression>
      <priority>WARNING</priority>
    </trigger>
  </triggers>
  <graphs>
    <graph>
      <uuid>g1</uuid>
      <name>CPU</name>
      <graph_items>
        <graph_item>
          <item><host>Linux by Zabbix agent</host><key>system.cpu.load[all,avg1]</key></item>
        </graph_item>
      </graph_items>
    </graph>
  </graphs>
</zabbix_export>`

func TestParse(t *testing.T) {
	e, err := Parse([]byte(sampleXML))
	if err != nil {
		t.Fatal(err)
	}
	if e.Version != "6.0" {
		t.Fatalf("version = %q", e.Version)
	}
	if len(e.Templates) != 1 {
		t.Fatalf("templates = %d, want 1", len(e.Templates))
	}
	tmpl := e.Templates[0]
	if len(tmpl.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(tmpl.Items))
	}
	if tmpl.Items[0].Key != "system.cpu.load[all,avg1]" {
		t.Fatalf("item key = %q", tmpl.Items[0].Key)
	}
	if len(tmpl.DiscoveryRules) != 1 {
		t.Fatalf("discovery rules = %d, want 1", len(tmpl.DiscoveryRules))
	}
	if len(tmpl.Macros) != 1 || tmpl.Macros[0].Macro != "{$THRESHOLD}" {
		t.Fatalf("macros = %+v", tmpl.Macros)
	}
	if len(e.Triggers) != 1 || len(e.Graphs) != 1 {
		t.Fatalf("triggers/graphs unexpected: %+v", e)
	}
}

func TestMap(t *testing.T) {
	e, err := Parse([]byte(sampleXML))
	if err != nil {
		t.Fatal(err)
	}
	m := Map(e)

	items := m.Templates[0].Items
	if items[0].Type != 0 || items[0].ValueType != 0 {
		t.Fatalf("item[0] type=%d value_type=%d, want 0/0", items[0].Type, items[0].ValueType)
	}
	if items[1].ValueType != 3 {
		t.Fatalf("item[1] value_type=%d, want 3", items[1].ValueType)
	}
	if m.Triggers[0].Priority != "WARNING" {
		t.Fatalf("trigger priority = %q", m.Triggers[0].Priority)
	}
	if m.Graphs[0].Items[0] != "Linux by Zabbix agent:system.cpu.load[all,avg1]" {
		t.Fatalf("graph item = %q", m.Graphs[0].Items[0])
	}
	if len(m.Templates[0].DiscoveryRules) != 1 {
		t.Fatalf("discovery rules = %d", len(m.Templates[0].DiscoveryRules))
	}
}

func TestItemTypeMapping(t *testing.T) {
	cases := map[string]int{
		"ZABBIX_PASSIVE": 0,
		"SNMPv2c":        1,
		"TRAP":           2,
		"SIMPLE":         3,
		"INTERNAL":       5,
		"ZABBIX_ACTIVE":  7,
		"CALCULATED":     15,
		"AGGREGATE":      16,
		"DEPENDENT":      18,
		"HTTPAGENT":      19,
		"UNKNOWN":        -1,
	}
	for in, want := range cases {
		if got := ItemType(in); got != want {
			t.Errorf("ItemType(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestValueTypeMapping(t *testing.T) {
	cases := map[string]int{
		"FLOAT":     0,
		"CHARACTER": 1,
		"LOG":       2,
		"UNSIGNED":  3,
		"TEXT":      4,
		"UNKNOWN":   -1,
	}
	for in, want := range cases {
		if got := ValueType(in); got != want {
			t.Errorf("ValueType(%q) = %d, want %d", in, got, want)
		}
	}
}
