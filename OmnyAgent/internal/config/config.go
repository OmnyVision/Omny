package config

import (
	"os"

	shared "omny.dev/pkg/config"
)

// Config — псевдоним для общей конфигурации агента.
type Config = shared.Agent

// Default возвращает настройки по умолчанию.
func Default() Config {
	hostname, _ := os.Hostname()
	return shared.Agent{
		QueueDir: "/var/lib/omny-agent", QueueBytes: 256 << 20,
		HealthListen: ":10055",
		Server:       "127.0.0.1",
		ServerActive: "",
		Hostname:     hostname,
		HostMetadata: "",
		ListenPort:   10050,
		Timeout:      3,
		LogFile:      "",
	}
}

// Load читает конфигурацию из path. При пустом пути возвращает Default.
func Load(path string) (Config, error) {
	cfg := Default()
	if err := (shared.Loader{Path: path}).Load(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
