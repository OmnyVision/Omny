package integration

import "testing"

func TestSlackMessage(t *testing.T) {
	m := SlackMessage("Problem detected")
	if m["text"] != "Problem detected" {
		t.Fatalf("text = %v", m["text"])
	}
}

func TestTelegramMessage(t *testing.T) {
	m := TelegramMessage("123", "hello")
	if m["chat_id"] != "123" || m["text"] != "hello" {
		t.Fatalf("payload = %v", m)
	}
}

func TestPagerDutyEvent(t *testing.T) {
	m := PagerDutyEvent("rk", "High CPU", "web-01", "critical")
	if m["routing_key"] != "rk" || m["event_action"] != "trigger" {
		t.Fatalf("payload = %v", m)
	}
	payload, ok := m["payload"].(map[string]any)
	if !ok {
		t.Fatalf("payload missing: %v", m)
	}
	if payload["summary"] != "High CPU" || payload["severity"] != "critical" {
		t.Fatalf("payload = %v", payload)
	}
}
