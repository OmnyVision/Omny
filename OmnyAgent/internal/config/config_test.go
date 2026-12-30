package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeployAgentLogsDisabled(t *testing.T) {
	cfg, err := Load("../../../OmnyDeploy/config/omny-agent.yaml")
	if err != nil || cfg.Validate() != nil || cfg.Logs.Enabled || len(cfg.Logs.Sources) == 0 {
		t.Fatalf("deploy YAML: enabled=%v, load=%v, validation=%v", cfg.Logs.Enabled, err, cfg.Validate())
	}
	if cfg.Server != "omny-server,omny-proxy" || cfg.ServerActive != "omny-server:10051" || cfg.Hostname != "omny-self" || cfg.QueueDir != "/var/lib/omny-agent" {
		t.Fatal("unexpected deployed agent identity or peers")
	}
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte("ServerActive: localhost:10051\nLogs:\n  Enabled: true\n  Sources:\n    - {Name: app, Path: /var/log/app.log}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.Validate() != nil || !cfg.Logs.Enabled {
		t.Fatalf("explicit opt-in: %v %v %v", cfg.Logs.Enabled, err, cfg.Validate())
	}
}
