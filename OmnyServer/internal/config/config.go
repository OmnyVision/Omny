package config

import (
	"encoding/hex"
	"fmt"
	"strings"

	shared "omny.dev/pkg/config"
)

// Config — псевдоним общей конфигурации сервера.
type Config struct {
	shared.Server          `yaml:",inline"`
	LogsControlListen      string                  `yaml:"logs_control_listen"`
	LogsTLS                *shared.TLS             `yaml:"logs_tls"`
	LogsControlFingerprint string                  `yaml:"logs_control_fingerprint"`
	ProxyBindings          map[string]ProxyBinding `yaml:"proxy_bindings"`
}

type ProxyBinding struct {
	ID   uint64 `yaml:"id"`
	Name string `yaml:"name"`
}

// Default возвращает значения по умолчанию для production.
func Default() Config {
	return Config{Server: shared.Server{
		Listen:        ":8080",
		GRPCListen:    ":9090",
		TrapperListen: ":10051",
		DB:            shared.DB{DSN: "", MaxOpenConns: 10, MaxIdleConns: 5},
		NATS:          shared.NATS{URL: "nats://localhost:4222", Stream: "omny"},
		Workers: shared.Workers{
			Pollers:       10,
			Preprocessors: 5,
			Triggers:      5,
			Alerters:      2,
			Discoverers:   1,
			Housekeepers:  1,
		},
		Logs: shared.LogsConfig{RetentionDays: 3},
		Base: shared.Base{Logging: shared.Logging{Level: "info", Format: "json"}},
	}}
}

// Load читает конфигурацию из path; пустой путь возвращает Default.
func Load(path string) (Config, error) {
	cfg := Default()
	if err := (shared.Loader{Path: path}).Load(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Проверка привязки удостоверения к постоянному имени и номеру прокси.
func (c Config) Validate() error {
	if err := c.Server.Validate(); err != nil {
		return err
	}
	if (c.LogsControlListen != "") != (c.LogsTLS != nil) || (c.LogsTLS != nil && c.LogsControlFingerprint == "") {
		return fmt.Errorf("logs_control_listen, logs_tls and logs_control_fingerprint are required for a separate logs listener")
	}
	transport := c.TLS
	if c.LogsTLS != nil {
		transport = *c.LogsTLS
	}
	if f := c.LogsControlFingerprint; f != "" {
		raw, err := hex.DecodeString(f)
		if err != nil || len(raw) != 32 || strings.ToLower(f) != f || transport.Mode != "cert" || transport.CAFile == "" || transport.InsecureSkipVerify {
			return fmt.Errorf("logs_control_fingerprint requires a lowercase SHA-256 fingerprint and mutual TLS")
		}
	}
	ids := make(map[uint64]string)
	names := make(map[string]uint64)
	for fingerprint, b := range c.ProxyBindings {
		raw, err := hex.DecodeString(fingerprint)
		if err != nil || len(raw) != 32 || strings.ToLower(fingerprint) != fingerprint || b.Name == "" || b.ID == 0 || b.ID > 1<<63-1 {
			return fmt.Errorf("invalid proxy binding %q", b.Name)
		}
		if (ids[b.ID] != "" && ids[b.ID] != b.Name) || (names[b.Name] != 0 && names[b.Name] != b.ID) {
			return fmt.Errorf("conflicting proxy binding %q", b.Name)
		}
		ids[b.ID] = b.Name
		names[b.Name] = b.ID
	}
	return nil
}
