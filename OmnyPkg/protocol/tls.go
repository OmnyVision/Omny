package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
)

// Режимы подключения/приёма TLS — битовые флаги, совместимые с Zabbix.
const (
	TLSConnectUnencrypted = 1
	TLSConnectPSK         = 2
	TLSConnectCert        = 4

	TLSAcceptUnencrypted = 1
	TLSAcceptPSK         = 2
	TLSAcceptCert        = 4
)

// PSK содержит идентификатор и секрет pre-shared key Omny.
type PSK struct {
	Identity string `json:"identity" yaml:"identity"`
	Secret   string `json:"secret" yaml:"secret"`
}

// Cert описывает сертификат/ключ/CA для режима "cert" (mTLS).
type Cert struct {
	CertFile           string `json:"cert_file" yaml:"cert_file"`
	KeyFile            string `json:"key_file" yaml:"key_file"`
	CAFile             string `json:"ca_file" yaml:"ca_file"`
	ServerName         string `json:"server_name" yaml:"server_name"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify" yaml:"insecure_skip_verify"`
}

// ModeUnencrypted/ModePSK/ModeCert — строковые значения режимов TLS.
const (
	ModeUnencrypted = "unencrypted"
	ModePSK         = "omny_psk"
	ModeZabbixPSK   = "zabbix_psk"
	ModeCert        = "cert"
)

// NormalizeMode приводит строковый режим к каноническому виду.
func NormalizeMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ModeUnencrypted
	}
	if mode == "psk" {
		return ModePSK
	}
	return mode
}

func ValidateTLSMode(mode string) error {
	switch NormalizeMode(mode) {
	case "", ModeUnencrypted, ModeCert, ModePSK:
		return nil
	case ModeZabbixPSK:
		return errors.New("zabbix_psk: native TLS PSK is not implemented")
	default:
		return fmt.Errorf("unknown tls mode %q", mode)
	}
}

// ResolveSecret читает секрет из файла или переменной окружения.
// Секрет никогда не выводится в сообщении об ошибке.
func ResolveSecret(file, env string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read secret file: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	if env != "" {
		if v := os.Getenv(env); v != "" {
			return v, nil
		}
		return "", fmt.Errorf("secret env var %q is not set", env)
	}
	return "", errors.New("secret not configured (set file or env reference)")
}

// LoadPSK собирает PSK из identity и секрета, заданного ссылкой (file/env).
func LoadPSK(identity, secretFile, secretEnv string) (PSK, error) {
	secret, err := ResolveSecret(secretFile, secretEnv)
	if err != nil {
		return PSK{}, err
	}
	return PSK{Identity: identity, Secret: secret}, nil
}

// ServerTLSConfig возвращает tls.Config для приёма соединений (accept).
// mode: unencrypted | omny_psk | cert. Для unencrypted возвращается nil (без TLS).
func ServerTLSConfig(mode string, psk PSK, cert *Cert) (*tls.Config, error) {
	switch NormalizeMode(mode) {
	case "", ModeUnencrypted:
		return nil, nil
	case ModePSK:
		c, pool, err := pskCertificate(psk)
		if err != nil {
			return nil, err
		}
		return &tls.Config{
			Certificates: []tls.Certificate{c},
			ClientCAs:    pool,
			ClientAuth:   tls.RequireAndVerifyClientCert,
			MinVersion:   tls.VersionTLS12,
		}, nil
	case ModeCert:
		if cert == nil {
			return nil, errors.New("cert mode requires cert/key")
		}
		c, err := tls.LoadX509KeyPair(cert.CertFile, cert.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("load cert/key: %w", err)
		}
		cfg := &tls.Config{
			Certificates: []tls.Certificate{c},
			MinVersion:   tls.VersionTLS12,
		}
		if cert.CAFile != "" {
			pool, err := loadCertPool(cert.CAFile)
			if err != nil {
				return nil, err
			}
			cfg.ClientCAs = pool
			cfg.ClientAuth = tls.RequireAndVerifyClientCert
		}
		return cfg, nil
	default:
		return nil, ValidateTLSMode(mode)
	}
}

// ClientTLSConfig возвращает tls.Config для подключения (connect).
// mode: unencrypted | omny_psk | cert. Для unencrypted возвращается nil (без TLS).
func ClientTLSConfig(mode string, psk PSK, cert *Cert) (*tls.Config, error) {
	switch NormalizeMode(mode) {
	case "", ModeUnencrypted:
		return nil, nil
	case ModePSK:
		c, pool, err := pskCertificate(psk)
		if err != nil {
			return nil, err
		}
		return &tls.Config{
			Certificates: []tls.Certificate{c},
			RootCAs:      pool,
			ServerName:   psk.Identity,
			MinVersion:   tls.VersionTLS12,
		}, nil
	case ModeCert:
		if cert == nil {
			return nil, errors.New("cert mode requires cert/key")
		}
		c, err := tls.LoadX509KeyPair(cert.CertFile, cert.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("load cert/key: %w", err)
		}
		cfg := &tls.Config{
			Certificates: []tls.Certificate{c},
			MinVersion:   tls.VersionTLS12,
		}
		if cert.CAFile != "" {
			pool, err := loadCertPool(cert.CAFile)
			if err != nil {
				return nil, err
			}
			cfg.RootCAs = pool
		}
		if cert.ServerName != "" {
			cfg.ServerName = cert.ServerName
		}
		cfg.InsecureSkipVerify = cert.InsecureSkipVerify
		return cfg, nil
	default:
		return nil, ValidateTLSMode(mode)
	}
}

func loadCertPool(path string) (*x509.CertPool, error) {
	ca, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ca file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("no CA certificates found")
	}
	return pool, nil
}

// pskCertificate детерминированно выводит сертификат и пул доверия из PSK.
// Обе стороны с одинаковым PSK получают идентичный сертификат, поэтому
// взаимная аутентификация проходит только при совпадении секрета.
func pskCertificate(psk PSK) (tls.Certificate, *x509.CertPool, error) {
	key, err := derivePSKKey(psk)
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	// Фиксированные временные границы и серийный номер делают сертификат
	// детерминированным (Ed25519-подпись детерминирована).
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: psk.Identity},
		DNSNames:              []string{psk.Identity},
		NotBefore:             time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("create psk certificate: %w", err)
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return cert, pool, nil
}

// derivePSKKey выводит детерминированный Ed25519-ключ из PSK identity+secret.
func derivePSKKey(psk PSK) (ed25519.PrivateKey, error) {
	secret, err := decodePSKSecret(psk.Secret)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write([]byte("omny-psk-v1\x00"))
	h.Write([]byte(psk.Identity))
	h.Write([]byte{0})
	h.Write(secret)
	return ed25519.NewKeyFromSeed(h.Sum(nil)), nil
}

// decodePSKSecret декодирует hex-секрет (формат Zabbix) или использует сырые байты.
func decodePSKSecret(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("psk secret is empty")
	}
	if b, err := hex.DecodeString(s); err == nil {
		return b, nil
	}
	return []byte(s), nil
}
