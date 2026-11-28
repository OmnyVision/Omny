package agent

import (
	"crypto/tls"

	"omny.dev/agent/internal/config"
	"omny.dev/pkg/protocol"
)

// serverTLSConfig строит tls.Config для приёма пассивных проверок (TLSAccept).
func serverTLSConfig(cfg config.Config) (*tls.Config, error) {
	mode := protocol.NormalizeMode(cfg.TLSAccept)
	var psk protocol.PSK
	if mode == protocol.ModePSK {
		var err error
		psk, err = protocol.LoadPSK(cfg.TLSPSKIdentity, cfg.TLSPSKFile, cfg.TLSPSKEnv)
		if err != nil {
			return nil, err
		}
	}
	cert := &protocol.Cert{
		CertFile:   cfg.TLSCertFile,
		KeyFile:    cfg.TLSKeyFile,
		CAFile:     cfg.TLSCAFile,
		ServerName: cfg.TLSServerName,
	}
	return protocol.ServerTLSConfig(mode, psk, cert)
}

// clientTLSConfig строит tls.Config для активного подключения к серверу (TLSConnect).
func clientTLSConfig(cfg config.Config) (*tls.Config, error) {
	mode := protocol.NormalizeMode(cfg.TLSConnect)
	var psk protocol.PSK
	if mode == protocol.ModePSK {
		var err error
		psk, err = protocol.LoadPSK(cfg.TLSPSKIdentity, cfg.TLSPSKFile, cfg.TLSPSKEnv)
		if err != nil {
			return nil, err
		}
	}
	cert := &protocol.Cert{
		CertFile:   cfg.TLSCertFile,
		KeyFile:    cfg.TLSKeyFile,
		CAFile:     cfg.TLSCAFile,
		ServerName: cfg.TLSServerName,
	}
	return protocol.ClientTLSConfig(mode, psk, cert)
}
