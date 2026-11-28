// Package snmp реализует SNMP polling (GET/WALK/BULK, v1/v2c/v3).
package snmp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"

	gatewayv1 "omny.dev/proto/gateway/v1"
)

// Backend собирает одно значение SNMP.
type Backend interface {
	Collect(ctx context.Context, req *gatewayv1.SNMPRequest) (*gatewayv1.SNMPResponse, error)
}

// Poller — SNMP-бэкенд на базе gosnmp.
type Poller struct {
	timeout time.Duration
}

func New() *Poller {
	return &Poller{timeout: 5 * time.Second}
}

// Collect выполняет GET/WALK/BULK и возвращает первое значение как строку.
func (p *Poller) Collect(ctx context.Context, req *gatewayv1.SNMPRequest) (*gatewayv1.SNMPResponse, error) {
	g := &gosnmp.GoSNMP{
		Target:    req.GetHost(),
		Port:      uint16(req.GetPort()),
		Community: req.GetCommunity(),
		Version:   version(req.GetVersion()),
		Timeout:   p.timeout,
	}
	if g.Port == 0 {
		g.Port = 161
	}
	if req.GetVersion() == "v3" {
		g.Version = gosnmp.Version3
		g.SecurityModel = gosnmp.UserSecurityModel
		g.SecurityParameters = securityParams(req)
	}

	if err := g.Connect(); err != nil {
		return &gatewayv1.SNMPResponse{Success: false, Error: err.Error()}, nil
	}
	defer g.Conn.Close()

	oids := []string{req.GetOid()}
	var result []gosnmp.SnmpPDU
	var err error
	switch strings.ToLower(req.GetMode()) {
	case "walk":
		result, err = g.WalkAll(req.GetOid())
	case "bulk":
		result, err = g.BulkWalkAll(req.GetOid())
	default:
		var packet *gosnmp.SnmpPacket
		packet, err = g.Get(oids)
		if packet != nil {
			result = packet.Variables
		}
	}
	if err != nil {
		return &gatewayv1.SNMPResponse{Success: false, Error: err.Error()}, nil
	}
	if len(result) == 0 {
		return &gatewayv1.SNMPResponse{Success: false, Error: "no SNMP value"}, nil
	}

	// Для walk/bulk возвращаем значения через запятую; для get — одно значение.
	var sb strings.Builder
	for i, pdu := range result {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(valueString(pdu))
	}
	return &gatewayv1.SNMPResponse{Success: true, Value: sb.String()}, nil
}

func version(v string) gosnmp.SnmpVersion {
	switch strings.ToLower(v) {
	case "v1":
		return gosnmp.Version1
	case "v3":
		return gosnmp.Version3
	default:
		return gosnmp.Version2c
	}
}

func securityParams(req *gatewayv1.SNMPRequest) *gosnmp.UsmSecurityParameters {
	sp := &gosnmp.UsmSecurityParameters{
		UserName:                 req.GetUsername(),
		AuthenticationPassphrase: req.GetAuthPassword(),
		PrivacyPassphrase:        req.GetPrivPassword(),
	}
	switch strings.ToLower(req.GetSecurityLevel()) {
	case "authnopriv":
		sp.AuthenticationProtocol = gosnmp.SHA
	case "authpriv":
		sp.AuthenticationProtocol = authProto(req.GetAuthProtocol())
		sp.PrivacyProtocol = privProto(req.GetPrivProtocol())
	}
	return sp
}

func authProto(p string) gosnmp.SnmpV3AuthProtocol {
	switch strings.ToUpper(p) {
	case "MD5":
		return gosnmp.MD5
	case "SHA256":
		return gosnmp.SHA256
	default:
		return gosnmp.SHA
	}
}

func privProto(p string) gosnmp.SnmpV3PrivProtocol {
	switch strings.ToUpper(p) {
	case "AES":
		return gosnmp.AES
	default:
		return gosnmp.DES
	}
}

func valueString(pdu gosnmp.SnmpPDU) string {
	switch pdu.Type {
	case gosnmp.OctetString:
		return string(pdu.Value.([]byte))
	case gosnmp.ObjectIdentifier:
		return pdu.Value.(string)
	default:
		return fmt.Sprintf("%v", pdu.Value)
	}
}
