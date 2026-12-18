package config

import "testing"

func TestReaderConfig(t *testing.T) {
	t.Setenv("LOGS_DSN", "dbname=omny_logs")
	t.Setenv("LOGS_MAX_CONNS", "4")
	t.Setenv("LOGS_QUERY_TIMEOUT", "650ms")
	t.Setenv("JWT_SECRET", "")
	if _, err := Load(false); err != nil {
		t.Fatalf("migration requires reader credentials: %v", err)
	}
	if _, err := Load(true); err == nil {
		t.Fatal("reader without verification secret")
	}
	t.Setenv("JWT_SECRET", "test")
	cfg, err := Load(true)
	if err != nil || cfg.MaxConns != 4 || cfg.Timeout.Milliseconds() != 650 {
		t.Fatal("reader settings", err)
	}
	for _, key := range []string{"LOGS_MAX_CONNS", "LOGS_QUERY_TIMEOUT"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "0")
			if _, err := Load(true); err == nil {
				t.Fatal("accepted zero")
			}
		})
	}
}

func TestControlResolution(t *testing.T) {
	for _, key := range []string{"LOGS_DSN", "JWT_SECRET", "LOGS_WRITER_DSN", "LOGS_TLS_CA", "LOGS_TLS_CERT", "LOGS_TLS_KEY"} {
		t.Setenv(key, "test")
	}
	t.Setenv("LOGS_CONTROL_ADDR", "omny-server:9090")
	for _, raw := range []string{"", "true", "false", "invalid"} {
		t.Setenv("LOGS_CONTROL_RESOLVE_ON_DIAL", raw)
		cfg, err := Load(true)
		if (err != nil) != (raw == "invalid") || cfg.ResolveControlOnDial != (raw == "true") {
			t.Errorf("setting %q: enabled=%t err=%v", raw, cfg.ResolveControlOnDial, err)
		}
	}
}
