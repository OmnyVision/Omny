package config

import (
	"strings"

	shared "omny.dev/pkg/config"
)

type Config struct {
	Listen    string `yaml:"listen"`
	ServerURL string `yaml:"server_url"`
}

// Validate проверяет обязательные параметры конфигурации webservice (накапливает все ошибки).
func (c Config) Validate() error {
	v := &shared.Validation{}
	if strings.TrimSpace(c.Listen) == "" {
		v.Addf("listen не задан")
	}
	if strings.TrimSpace(c.ServerURL) == "" {
		v.Addf("server_url обязателен")
	}
	return v.Err()
}

// Default возвращает значения по умолчанию для production.
func Default() Config {
	return Config{
		Listen:    ":8081",
		ServerURL: "http://localhost:8080",
	}
}

// Load читает конфигурацию из path; при пустом path возвращает Default.
func Load(path string) (Config, error) {
	cfg := Default()
	if err := (shared.Loader{Path: path}).Load(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
