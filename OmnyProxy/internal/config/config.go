package config

import (
	"time"

	shared "omny.dev/pkg/config"
)

type Config struct {
	shared.Proxy `yaml:",inline"`
	Name         string `yaml:"name"`
}

// Default возвращает значения по умолчанию для продакшена.
func Default() Config {
	return Config{Name: "omny-proxy", Proxy: shared.Proxy{
		HealthListen:  ":10053",
		Mode:          "active",
		Server:        "localhost:9090",
		TrapperListen: ":10051",
		Spool: shared.Spool{
			Path:          "./spool.dat",
			MaxSizeMB:     1024,
			FlushInterval: "5s",
		},
	}}
}

// Load читает конфигурацию из файла path. При пустом path возвращает Default.
func Load(path string) (Config, error) {
	cfg := Default()
	if err := (shared.Loader{Path: path}).Load(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// FlushInterval разбирает cfg.Spool.FlushInterval и при ошибке возвращает значение по умолчанию.
func FlushInterval(c Config) time.Duration {
	d, err := time.ParseDuration(c.Spool.FlushInterval)
	if err != nil || d <= 0 {
		return 5 * time.Second
	}
	return d
}
