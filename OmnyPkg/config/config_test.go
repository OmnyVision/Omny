package config

import (
	"encoding/json"
	"testing"
)

func TestServerJSONRoundTrip(t *testing.T) {
	in := Server{
		Listen:        ":8080",
		GRPCListen:    ":9090",
		TrapperListen: ":10051",
		DB:            DB{DSN: "postgres://omny:secret@localhost:5432/omny"},
		NATS:          NATS{URL: "nats://localhost:4222"},
		Workers:       Workers{Pollers: 10, Preprocessors: 5, Triggers: 5, Alerters: 2},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Server
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Listen != ":8080" || out.Workers.Pollers != 10 || out.DB.DSN != in.DB.DSN {
		t.Fatalf("bad round trip: %+v", out)
	}
}

func TestAgentJSONRoundTrip(t *testing.T) {
	in := Agent{
		Server:       "omny-server.example.com,10.0.0.10",
		ServerActive: "omny-server.example.com:10051",
		Hostname:     "web-01",
		HostMetadata: "linux nginx",
		ListenPort:   10050,
		Timeout:      3,
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Agent
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Hostname != "web-01" || out.ListenPort != 10050 {
		t.Fatalf("bad round trip: %+v", out)
	}
}

func TestProxyJSONRoundTrip(t *testing.T) {
	in := Proxy{
		Mode:          "active",
		Server:        "omny-server.example.com:9090",
		TrapperListen: ":10051",
		Spool:         Spool{Path: "/var/lib/omny-proxy/spool", MaxSizeMB: 1024, FlushInterval: "5s"},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Proxy
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Mode != "active" || out.Spool.MaxSizeMB != 1024 {
		t.Fatalf("bad round trip: %+v", out)
	}
}
