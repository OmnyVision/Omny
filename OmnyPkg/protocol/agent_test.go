package protocol

import (
	"encoding/json"
	"testing"
)

func TestPassiveRequestResponse(t *testing.T) {
	req := PassiveRequest{Request: "system.cpu.load[all,avg1]"}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"request":"system.cpu.load[all,avg1]"}` {
		t.Fatalf("unexpected request: %s", b)
	}

	var resp PassiveResponse
	if err := json.Unmarshal([]byte(`{"response":"0.42"}`), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Response != "0.42" {
		t.Fatalf("unexpected response: %q", resp.Response)
	}
}

func TestActiveChecksRoundTrip(t *testing.T) {
	req := ActiveChecksRequest{
		Request:      string(RequestActiveChecks),
		Host:         "web-01",
		HostMetadata: "linux nginx",
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got ActiveChecksRequest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Host != "web-01" || got.HostMetadata != "linux nginx" {
		t.Fatalf("bad round trip: %+v", got)
	}
}

func TestActiveChecksResponseRoundTrip(t *testing.T) {
	resp := ActiveChecksResponse{
		Response: ResponseSuccess,
		Data: []ActiveCheckItem{
			{Key: "system.cpu.load[all,avg1]", Delay: "30", LastLogSize: 0, Mtime: 0},
		},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var got ActiveChecksResponse
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || got.Data[0].Key != "system.cpu.load[all,avg1]" {
		t.Fatalf("bad round trip: %+v", got)
	}
}

func TestAgentDataRoundTrip(t *testing.T) {
	req := AgentDataRequest{
		Request: string(RequestAgentData),
		Session: "sess-1",
		Host:    "web-01",
		Data: []AgentData{
			{Host: "web-01", Key: "system.cpu.load[all,avg1]", Value: "0.42", Clock: 1699999999, NS: 123},
			{Host: "web-01", Key: "log[/var/log/app.log,error]", Value: "ERROR: boom", Clock: 1699999999, NS: 124, LastLogSize: 12345, Mtime: 1699999999, LogEventID: 0, Severity: 4},
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got AgentDataRequest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 2 || got.Data[0].Value != "0.42" {
		t.Fatalf("bad round trip: %+v", got)
	}
	if got.Data[1].Severity != 4 || got.Data[1].LastLogSize != 12345 {
		t.Fatalf("log fields lost: %+v", got.Data[1])
	}
}

func TestSenderDataRoundTrip(t *testing.T) {
	req := SenderDataRequest{
		Request: string(RequestSenderData),
		Data:    []SenderData{{Host: "web-01", Key: "custom.metric", Value: "42"}},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got SenderDataRequest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || got.Data[0].Value != "42" {
		t.Fatalf("bad round trip: %+v", got)
	}
}

func TestIsJSON(t *testing.T) {
	cases := []struct {
		in   []byte
		want bool
	}{
		{[]byte(`{"request":"x"}`), true},
		{[]byte("  {\"request\":\"x\"}"), true},
		{[]byte("\n\t{\"request\":\"x\"}"), true},
		{[]byte("system.cpu.load\n"), false},
		{[]byte("0.42\n"), false},
		{[]byte(""), false},
	}
	for _, c := range cases {
		if got := IsJSON(c.in); got != c.want {
			t.Errorf("IsJSON(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestIsNotSupported(t *testing.T) {
	if !IsNotSupported("ZBX_NOTSUPPORTED: Unsupported item key.") {
		t.Error("expected not-supported")
	}
	if IsNotSupported("0.42") {
		t.Error("unexpected not-supported")
	}
}

func TestParseRequestType(t *testing.T) {
	cases := []struct {
		in   string
		want RequestType
	}{
		{"active checks", RequestActiveChecks},
		{"agent data", RequestAgentData},
		{"sender data", RequestSenderData},
		{"log data", RequestLogData},
		{"system.cpu.load", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := ParseRequestType(c.in); got != c.want {
			t.Errorf("ParseRequestType(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestLogDataRoundTrip(t *testing.T) {
	req := LogDataRequest{
		Request: string(RequestLogData),
		Host:    "web-01",
		Data: []LogEntry{
			{Host: "web-01", Source: "auth", Clock: 1699999999, NS: 1, Severity: "INFO", Message: "session opened"},
			{Host: "web-01", Source: "syslog", Clock: 1699999999, NS: 2, Severity: "ERROR", Message: "disk full"},
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got LogDataRequest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 2 || got.Data[0].Source != "auth" || got.Data[1].Severity != "ERROR" {
		t.Fatalf("bad round trip: %+v", got)
	}
}

func TestPlainCodec(t *testing.T) {
	if got := string(EncodePlainRequest("system.cpu.load")); got != "system.cpu.load\n" {
		t.Errorf("encode: %q", got)
	}
	if got := DecodePlainResponse([]byte("0.42\n")); got != "0.42" {
		t.Errorf("decode: %q", got)
	}
	if got := DecodePlainResponse([]byte("0.42\r\n")); got != "0.42" {
		t.Errorf("decode crlf: %q", got)
	}
}
