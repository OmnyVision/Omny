package config

import (
	"crypto/tls"
	"os"
	"strings"

	"omny.dev/pkg/protocol"
)

// ExpandEnv заменяет вхождения ${VAR} (и $VAR) значениями переменных окружения.
// Используется для подстановки секретов в конфигурационные файлы.
func ExpandEnv(data []byte) []byte {
	return []byte(os.Expand(string(data), os.Getenv))
}

// TLS содержит общие для всех сервисов настройки TLS.
// Секреты (PSK secret, ключ сертификата) задаются ссылками (file/env), а не plaintext.
type TLS struct {
	Mode               string `json:"mode" yaml:"mode" toml:"mode"` // unencrypted | omny_psk | cert
	CertFile           string `json:"cert_file" yaml:"cert_file" toml:"cert_file"`
	KeyFile            string `json:"key_file" yaml:"key_file" toml:"key_file"`
	CAFile             string `json:"ca_file" yaml:"ca_file" toml:"ca_file"`
	ServerName         string `json:"server_name" yaml:"server_name" toml:"server_name"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify" yaml:"insecure_skip_verify" toml:"insecure_skip_verify"`
	PSKIdentity        string `json:"psk_identity" yaml:"psk_identity" toml:"psk_identity"`
	PSKFile            string `json:"psk_file" yaml:"psk_file" toml:"psk_file"`
	PSKEnv             string `json:"psk_env" yaml:"psk_env" toml:"psk_env"`
}

// PSK содержит настройки pre-shared key (идентификатор и ссылка на секрет).
type PSK struct {
	Identity string `json:"identity" yaml:"identity" toml:"identity"`
	File     string `json:"file" yaml:"file" toml:"file"`
	Env      string `json:"env" yaml:"env" toml:"env"`
}

// ToProtocolCert возвращает protocol.Cert из настроек TLS.
func (t TLS) ToProtocolCert() *protocol.Cert {
	return &protocol.Cert{
		CertFile:           t.CertFile,
		KeyFile:            t.KeyFile,
		CAFile:             t.CAFile,
		ServerName:         t.ServerName,
		InsecureSkipVerify: t.InsecureSkipVerify,
	}
}

// ToProtocolPSK разрешает PSK-секрет из file/env и возвращает protocol.PSK.
func (t TLS) ToProtocolPSK() (protocol.PSK, error) {
	return protocol.LoadPSK(t.PSKIdentity, t.PSKFile, t.PSKEnv)
}

// ServerTLSConfig строит tls.Config для приёма соединений (accept).
func (t TLS) ServerTLSConfig() (*tls.Config, error) {
	mode := protocol.NormalizeMode(t.Mode)
	var psk protocol.PSK
	if mode == protocol.ModePSK {
		var err error
		psk, err = t.ToProtocolPSK()
		if err != nil {
			return nil, err
		}
	}
	return protocol.ServerTLSConfig(mode, psk, t.ToProtocolCert())
}

// ClientTLSConfig строит tls.Config для подключения (connect).
func (t TLS) ClientTLSConfig() (*tls.Config, error) {
	mode := protocol.NormalizeMode(t.Mode)
	var psk protocol.PSK
	if mode == protocol.ModePSK {
		var err error
		psk, err = t.ToProtocolPSK()
		if err != nil {
			return nil, err
		}
	}
	return protocol.ClientTLSConfig(mode, psk, t.ToProtocolCert())
}

type Logging struct {
	Level  string `json:"level" yaml:"level" toml:"level"`    // допустимые значения: debug | info | warn | error
	Format string `json:"format" yaml:"format" toml:"format"` // допустимые значения: json | text
}

type DB struct {
	DSN          string `json:"dsn" yaml:"dsn" toml:"dsn"`
	MaxOpenConns int    `json:"max_open_conns" yaml:"max_open_conns" toml:"max_open_conns"`
	MaxIdleConns int    `json:"max_idle_conns" yaml:"max_idle_conns" toml:"max_idle_conns"`
}

// NATS содержит настройки NATS JetStream.
// URL может быть списком адресов через запятую (NATS cluster).
type NATS struct {
	URL    string `json:"url" yaml:"url" toml:"url"`
	Stream string `json:"stream" yaml:"stream" toml:"stream"`
}

// Workers содержит размеры пулов воркеров для omny-server.
type Workers struct {
	Pollers       int `json:"pollers" yaml:"pollers" toml:"pollers"`
	Preprocessors int `json:"preprocessors" yaml:"preprocessors" toml:"preprocessors"`
	Triggers      int `json:"triggers" yaml:"triggers" toml:"triggers"`
	Alerters      int `json:"alerters" yaml:"alerters" toml:"alerters"`
	Discoverers   int `json:"discoverers" yaml:"discoverers" toml:"discoverers"`
	Housekeepers  int `json:"housekeepers" yaml:"housekeepers" toml:"housekeepers"`
}

func validateTLS(v *Validation, role, value string, required bool) {
	mode := protocol.NormalizeMode(value)
	if err := protocol.ValidateTLSMode(mode); err != nil {
		v.Addf("%s: %v", role, err)
		return
	}
	if required && (mode == "" || mode == protocol.ModeUnencrypted) {
		v.Addf("%s requires omny_psk or cert in production", role)
	}
}

// Validate проверяет обязательные параметры и диапазоны значений конфигурации сервера.
func (s Server) Validate() error {
	v := &Validation{}
	validateTLS(v, "tls", s.TLS.Mode, s.IsProduction())
	validateTLS(v, "agent_tls.accept", s.AgentTLS.Accept.Mode, s.IsProduction() && s.IsWorker())
	validateTLS(v, "agent_tls.connect", s.AgentTLS.Connect.Mode, s.IsProduction() && s.IsWorker())
	if strings.TrimSpace(s.Listen) == "" {
		v.Addf("listen не задан")
	}
	if strings.TrimSpace(s.TrapperListen) == "" {
		v.Addf("trapper_listen не задан")
	}
	if strings.TrimSpace(s.JWTSecret) == "" {
		v.Addf("jwt_secret обязателен: задайте JWT_SECRET в окружении")
	}
	if s.Workers.Pollers <= 0 {
		v.Addf("workers.pollers должен быть > 0")
	}
	if s.DB.DSN != "" && !strings.HasPrefix(s.DB.DSN, "postgres://") && !strings.HasPrefix(s.DB.DSN, "postgresql://") {
		v.Addf("db.dsn должен начинаться с postgres:// или postgresql://")
	}
	if r := strings.ToLower(strings.TrimSpace(s.Role)); r != "" && r != RoleAPI && r != RoleWorker && r != RoleAll {
		v.Addf("role должен быть api | worker | all")
	}
	if p := strings.ToLower(strings.TrimSpace(s.DeploymentProfile)); p != "" && p != "single" && p != "standard" && p != "large" {
		v.Addf("deployment_profile должен быть single | standard | large")
	}
	if s.WorkerCount < 0 {
		v.Addf("worker_count должен быть >= 0")
	}
	if s.WorkerID < 0 {
		v.Addf("worker_id должен быть >= 0")
	}
	if s.WorkerCount > 1 && s.WorkerID >= s.WorkerCount {
		v.Addf("worker_id должен быть < worker_count")
	}
	return v.Err()
}

// AgentTLS — TLS для соединений с агентами (accept — trapper, connect — poller).
type AgentTLS struct {
	Accept  TLS `json:"accept" yaml:"accept" toml:"accept"`
	Connect TLS `json:"connect" yaml:"connect" toml:"connect"`
}

// RateLimit — настройки ограничения частоты запросов REST API.
type RateLimit struct {
	RequestsPerMinute int   `json:"requests_per_minute" yaml:"requests_per_minute" toml:"requests_per_minute"`
	BodyLimitBytes    int64 `json:"body_limit_bytes" yaml:"body_limit_bytes" toml:"body_limit_bytes"`
}

// LogsConfig позволяет читать конфигурации OmnyServer до схемы 00035.
// Срок хранения журналов задаёт LOGS_RETENTION_DAYS в OmnyLogs.
type LogsConfig struct {
	RetentionDays int `json:"retention_days" yaml:"retention_days" toml:"retention_days"`
}

// Server — конфигурация omny-server (см. docs_server.md).
type Server struct {
	IngestSources     map[string][]string `json:"ingest_sources,omitempty" yaml:"ingest_sources,omitempty" toml:"ingest_sources,omitempty"`
	PollJournal       string              `json:"poll_journal" yaml:"poll_journal" toml:"poll_journal"`
	Base              `yaml:",inline"`
	Listen            string     `json:"listen" yaml:"listen" toml:"listen"` // REST API
	GRPCListen        string     `json:"grpc_listen" yaml:"grpc_listen" toml:"grpc_listen"`
	TrapperListen     string     `json:"trapper_listen" yaml:"trapper_listen" toml:"trapper_listen"` // активные агенты
	Gateway           string     `json:"gateway" yaml:"gateway" toml:"gateway"`                      // gRPC-адрес omny-gateway (SNMP/JMX)
	DB                DB         `json:"db" yaml:"db" toml:"db"`
	NATS              NATS       `json:"nats" yaml:"nats" toml:"nats"`
	Workers           Workers    `json:"workers" yaml:"workers" toml:"workers"`
	JWTSecret         string     `json:"jwt_secret" yaml:"jwt_secret" toml:"jwt_secret"`
	AgentTLS          AgentTLS   `json:"agent_tls" yaml:"agent_tls" toml:"agent_tls"`
	RateLimit         RateLimit  `json:"rate_limit" yaml:"rate_limit" toml:"rate_limit"`
	Logs              LogsConfig `json:"logs" yaml:"logs" toml:"logs"`
	Role              string     `json:"role" yaml:"role" toml:"role"`                                           // api | worker | all
	DeploymentProfile string     `json:"deployment_profile" yaml:"deployment_profile" toml:"deployment_profile"` // single | standard | large
	WorkerID          int        `json:"worker_id" yaml:"worker_id" toml:"worker_id"`                            // 0-based shard index
	WorkerCount       int        `json:"worker_count" yaml:"worker_count" toml:"worker_count"`                   // total worker shards
}

// RoleAPI/RoleWorker/RoleAll — допустимые значения роли сервера.
const (
	RoleAPI    = "api"
	RoleWorker = "worker"
	RoleAll    = "all"
)

// IsAPI сообщает, обслуживает ли сервер REST/gRPC/WebSocket API.
func (s Server) IsAPI() bool {
	r := strings.ToLower(strings.TrimSpace(s.Role))
	return r == "" || r == RoleAPI || r == RoleAll
}

// IsWorker сообщает, выполняет ли сервер фоновые задачи (scheduler/trapper/alerter/...).
func (s Server) IsWorker() bool {
	r := strings.ToLower(strings.TrimSpace(s.Role))
	return r == "" || r == RoleWorker || r == RoleAll
}

// ApplyDeploymentProfile применяет профиль развёртывания (single|standard|large),
// задавая число worker-шардов, если оно не задано явно.
func (s *Server) ApplyDeploymentProfile() {
	switch strings.ToLower(strings.TrimSpace(s.DeploymentProfile)) {
	case "single":
		s.WorkerCount = 1
	case "standard":
		if s.WorkerCount == 0 {
			s.WorkerCount = 3
		}
	case "large":
		if s.WorkerCount == 0 {
			s.WorkerCount = 8
		}
	}
}

// IsProduction сообщает, включён ли production-профиль (требует TLS).
func (a Agent) IsProduction() bool {
	return strings.EqualFold(strings.TrimSpace(a.Profile), "production")
}

// Validate проверяет обязательные параметры конфигурации агента.
func (a Agent) Validate() error {
	v := &Validation{}
	if a.ServerActive != "" && (strings.TrimSpace(a.QueueDir) == "" || a.QueueBytes <= 0) {
		v.Addf("active agent requires QueueDir and positive QueueBytes")
	}
	if a.ListenPort <= 0 || a.ListenPort > 65535 {
		v.Addf("ListenPort должен быть в диапазоне 1..65535")
	}
	if a.ServerActive == "" && strings.TrimSpace(a.Server) == "" {
		v.Addf("нужно задать Server (пассивный режим) или ServerActive (активный режим)")
	}
	if a.Logs.Enabled && len(a.Logs.Sources) > 0 && strings.TrimSpace(a.ServerActive) == "" {
		v.Addf("логи требуют активный режим (ServerActive)")
	}
	validateTLS(v, "TLSAccept", a.TLSAccept, a.IsProduction())
	validateTLS(v, "TLSConnect", a.TLSConnect, a.IsProduction() && a.ServerActive != "")
	_, err := protocol.ParseFormat(a.ActiveFormat)
	v.Add(err)
	return v.Err()
}

// Agent — конфигурация omny-agent. Имена полей следуют соглашению Zabbix agent
// для привычности (см. docs_agent.md).
type Agent struct {
	ActiveFormat   string         `json:"ActiveFormat" yaml:"ActiveFormat" toml:"ActiveFormat"`
	QueueDir       string         `json:"QueueDir" yaml:"QueueDir" toml:"QueueDir"`
	QueueBytes     int64          `json:"QueueBytes" yaml:"QueueBytes" toml:"QueueBytes"`
	Profile        string         `json:"Profile" yaml:"Profile" toml:"Profile"` // development | production
	HealthListen   string         `json:"HealthListen" yaml:"HealthListen" toml:"HealthListen"`
	Server         string         `json:"Server" yaml:"Server" toml:"Server"`
	ServerActive   string         `json:"ServerActive" yaml:"ServerActive" toml:"ServerActive"`
	Hostname       string         `json:"Hostname" yaml:"Hostname" toml:"Hostname"`
	HostMetadata   string         `json:"HostMetadata" yaml:"HostMetadata" toml:"HostMetadata"`
	ListenPort     int            `json:"ListenPort" yaml:"ListenPort" toml:"ListenPort"`
	Timeout        int            `json:"Timeout" yaml:"Timeout" toml:"Timeout"`
	LogFile        string         `json:"LogFile" yaml:"LogFile" toml:"LogFile"`
	AllowKey       []string       `json:"AllowKey" yaml:"AllowKey" toml:"AllowKey"`
	DenyKey        []string       `json:"DenyKey" yaml:"DenyKey" toml:"DenyKey"`
	TLSConnect     string         `json:"TLSConnect" yaml:"TLSConnect" toml:"TLSConnect"`
	TLSAccept      string         `json:"TLSAccept" yaml:"TLSAccept" toml:"TLSAccept"`
	TLSPSKIdentity string         `json:"TLSPSKIdentity" yaml:"TLSPSKIdentity" toml:"TLSPSKIdentity"`
	TLSPSKFile     string         `json:"TLSPSKFile" yaml:"TLSPSKFile" toml:"TLSPSKFile"`
	TLSPSKEnv      string         `json:"TLSPSKEnv" yaml:"TLSPSKEnv" toml:"TLSPSKEnv"`
	TLSCertFile    string         `json:"TLSCertFile" yaml:"TLSCertFile" toml:"TLSCertFile"`
	TLSKeyFile     string         `json:"TLSKeyFile" yaml:"TLSKeyFile" toml:"TLSKeyFile"`
	TLSCAFile      string         `json:"TLSCAFile" yaml:"TLSCAFile" toml:"TLSCAFile"`
	TLSServerName  string         `json:"TLSServerName" yaml:"TLSServerName" toml:"TLSServerName"`
	Logs           Logs           `json:"Logs" yaml:"Logs" toml:"Logs"`
	Plugins        map[string]any `json:"Plugins" yaml:"Plugins" toml:"Plugins"`
}

// LogSource — один источник логов (файл + вид/тип).
type LogSource struct {
	Name string `json:"Name" yaml:"Name" toml:"Name"` // auth, syslog, nginx...
	Path string `json:"Path" yaml:"Path" toml:"Path"`
}

// Logs — настройки сбора логов ВМ.
type Logs struct {
	Autonomous bool        `json:"Autonomous,omitempty" yaml:"Autonomous" toml:"Autonomous"`
	Address    string      `json:"Address,omitempty" yaml:"Address" toml:"Address"`
	TLS        TLS         `json:"TLS,omitempty" yaml:"TLS" toml:"TLS"`
	Enabled    bool        `json:"Enabled" yaml:"Enabled" toml:"Enabled"`
	Sources    []LogSource `json:"Sources" yaml:"Sources" toml:"Sources"`
}

// Spool содержит настройки локального спула omny-proxy.
type Spool struct {
	Path          string `json:"path" yaml:"path" toml:"path"`
	MaxSizeMB     int    `json:"max_size_mb" yaml:"max_size_mb" toml:"max_size_mb"`
	FlushInterval string `json:"flush_interval" yaml:"flush_interval" toml:"flush_interval"`
}

// Validate проверяет обязательные параметры конфигурации прокси.
func (p Proxy) Validate() error {
	v := &Validation{}
	validateTLS(v, "tls.connect", p.TLS.Mode, p.IsProduction())
	validateTLS(v, "agent_tls.accept", p.AgentTLS.Accept.Mode, p.IsProduction())
	validateTLS(v, "agent_tls.connect", p.AgentTLS.Connect.Mode, p.IsProduction())
	if p.Mode != "active" && p.Mode != "passive" {
		v.Addf("mode должен быть active или passive")
	}
	if strings.TrimSpace(p.Server) == "" {
		v.Addf("server (адрес omny-server по gRPC) обязателен")
	}
	if p.Spool.MaxSizeMB <= 0 {
		v.Addf("spool.max_size_mb должен быть > 0")
	}
	return v.Err()
}

// Proxy — конфигурация omny-proxy (см. docs_proxy.md).
type Proxy struct {
	AgentTLS      AgentTLS `json:"agent_tls" yaml:"agent_tls" toml:"agent_tls"`
	Base          `yaml:",inline"`
	HealthListen  string `json:"health_listen" yaml:"health_listen" toml:"health_listen"`
	Mode          string `json:"mode" yaml:"mode" toml:"mode"` // допустимые значения: active | passive
	Server        string `json:"server" yaml:"server" toml:"server"`
	TrapperListen string `json:"trapper_listen" yaml:"trapper_listen" toml:"trapper_listen"`
	Spool         Spool  `json:"spool" yaml:"spool" toml:"spool"`
}
