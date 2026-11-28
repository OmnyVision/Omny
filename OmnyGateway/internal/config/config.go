package config

import (
	"strings"

	shared "omny.dev/pkg/config"
)

type Jolokia struct {
	Scheme   string `yaml:"scheme"`
	CAFile   string `yaml:"ca_file"`
	MaxBytes int64  `yaml:"max_response_bytes"`
}

type Rule struct {
	Source string `yaml:"source"`
	OID    string `yaml:"oid"`
	Host   string `yaml:"host"`
	Key    string `yaml:"key"`
	Type   string `yaml:"type"`
}

type Traps struct {
	Server   string     `yaml:"server"`
	Path     string     `yaml:"queue_path"`
	Capacity int        `yaml:"queue_capacity"`
	TLS      shared.TLS `yaml:"tls"`
	Rules    []Rule     `yaml:"rules"`
}

type Config struct {
	Jolokia        Jolokia    `yaml:"jolokia"`
	Traps          Traps      `yaml:"traps"`
	GRPCListen     string     `yaml:"grpc_listen"`     // адрес прослушивания gRPC GatewayService
	SNMPTrapListen string     `yaml:"snmptrap_listen"` // UDP-адрес приёма SNMP-трапов
	HealthListen   string     `yaml:"health_listen"`   // HTTP health/readiness
	TLS            shared.TLS `yaml:"tls"`             // mTLS для gRPC GatewayService
}

// Validate проверяет обязательные параметры конфигурации шлюза (накапливает все ошибки).
func (c Config) Validate() error {
	v := &shared.Validation{}
	if strings.TrimSpace(c.GRPCListen) == "" {
		v.Addf("grpc_listen не задан")
	}
	if strings.TrimSpace(c.SNMPTrapListen) == "" {
		v.Addf("snmptrap_listen не задан")
	}
	return v.Err()
}

func Default() Config {
	return Config{
		Jolokia:        Jolokia{Scheme: "http", MaxBytes: 1 << 20},
		Traps:          Traps{Server: "omny-server:10051", Path: "/var/lib/omny-gateway/traps.db", Capacity: 4096},
		GRPCListen:     ":9091",
		SNMPTrapListen: ":162",
		HealthListen:   ":9092",
	}
}

// Load читает конфигурацию из файла path; при пустом path возвращает Default.
func Load(path string) (Config, error) {
	cfg := Default()
	if err := (shared.Loader{Path: path}).Load(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
