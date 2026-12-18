package config

import (
	"errors"
	"os"
	"strconv"
	"time"
)

type Config struct {
	ResolveControlOnDial                                                  bool
	StateDir                                                              string
	Control, WriterDSN, WriterPassword, TCP, GRPC, CA, Cert, Key, Adapter string
	RetentionDays                                                         int
	Listen, DSN, JWTSecret                                                string
	MaxConns                                                              int32
	Timeout                                                               time.Duration
}

func Load(serve bool) (Config, error) {
	c := Config{Listen: ":8080", DSN: os.Getenv("LOGS_DSN"), JWTSecret: os.Getenv("JWT_SECRET"), MaxConns: 10, Timeout: 5 * time.Second}
	if c.DSN == "" {
		return c, errors.New("LOGS_DSN required")
	}
	if !serve {
		return c, nil
	}
	if c.JWTSecret == "" {
		return c, errors.New("JWT_SECRET required")
	}
	if v := os.Getenv("LOGS_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("LOGS_MAX_CONNS"); v != "" {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n < 1 {
			return c, errors.New("LOGS_MAX_CONNS must be a positive integer")
		}
		c.MaxConns = int32(n)
	}
	if v := os.Getenv("LOGS_QUERY_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return c, errors.New("LOGS_QUERY_TIMEOUT must be a positive duration")
		}
		c.Timeout = d
	}
	c.Control = os.Getenv("LOGS_CONTROL_ADDR")
	c.StateDir = os.Getenv("LOGS_STATE_DIR")
	if c.StateDir != "" && c.Control == "" {
		return c, errors.New("autonomy requires LOGS_CONTROL_ADDR")
	}
	if c.Control != "" {
		if raw := os.Getenv("LOGS_CONTROL_RESOLVE_ON_DIAL"); raw != "" {
			enabled, err := strconv.ParseBool(raw)
			if err != nil {
				return c, errors.New("LOGS_CONTROL_RESOLVE_ON_DIAL must be a boolean")
			}
			c.ResolveControlOnDial = enabled
		}
		c.WriterDSN = os.Getenv("LOGS_WRITER_DSN")
		c.WriterPassword = os.Getenv("LOGS_WRITER_PASSWORD")
		c.CA = os.Getenv("LOGS_TLS_CA")
		c.Cert = os.Getenv("LOGS_TLS_CERT")
		c.Key = os.Getenv("LOGS_TLS_KEY")
		c.Adapter = os.Getenv("LOGS_ADAPTER_FINGERPRINT")
		if c.CA == "" || c.Cert == "" || c.Key == "" || c.WriterDSN == "" {
			return c, errors.New("ingest requires LOGS_TLS_CA, LOGS_TLS_CERT, LOGS_TLS_KEY and LOGS_WRITER_DSN")
		}
		c.TCP = os.Getenv("LOGS_TCP_LISTEN")
		if c.TCP == "" {
			c.TCP = ":10051"
		}
		c.GRPC = os.Getenv("LOGS_GRPC_LISTEN")
		if c.GRPC == "" {
			c.GRPC = ":9090"
		}
		c.RetentionDays = 3
		if v := os.Getenv("LOGS_RETENTION_DAYS"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 36500 {
				return c, errors.New("LOGS_RETENTION_DAYS outside 1..36500")
			}
			c.RetentionDays = n
		}
	}
	return c, nil
}
