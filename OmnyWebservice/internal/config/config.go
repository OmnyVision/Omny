package config

import (
	"net/url"
	"strings"
	"time"

	shared "omny.dev/pkg/config"
)

type Report struct {
	AllowAnonymous bool          `yaml:"allow_anonymous"`
	MaxHosts       int           `yaml:"max_hosts"`
	MaxPages       int           `yaml:"max_pages"`
	MaxBytes       int64         `yaml:"max_bytes"`
	MaxPDFPages    int           `yaml:"max_pdf_pages"`
	Timeout        time.Duration `yaml:"timeout"`
}

type Config struct {
	Report    Report `yaml:"report"`
	Listen    string `yaml:"listen"`
	ServerURL string `yaml:"server_url"`
}

// Validate проверяет обязательные параметры конфигурации webservice (накапливает все ошибки).
func (c Config) Validate() error {
	v := &shared.Validation{}
	if strings.TrimSpace(c.Listen) == "" {
		v.Addf("listen не задан")
	}
	u, err := url.Parse(c.ServerURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		v.Addf("server_url должен быть базовым HTTP(S) URL без учётных данных и параметров")
	}
	if c.Report.MaxHosts < 1 || c.Report.MaxBytes < 1 || c.Report.MaxPages < 1 || c.Report.MaxPDFPages < 1 || c.Report.Timeout <= 0 {
		v.Addf("report limits and timeout must be positive")
	}
	return v.Err()
}

// Default возвращает значения по умолчанию для production.
func Default() Config {
	return Config{
		Listen:    ":8081",
		Report:    Report{MaxHosts: 10000, MaxPages: 200, MaxBytes: 32 << 20, MaxPDFPages: 2000, Timeout: 30 * time.Second},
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
