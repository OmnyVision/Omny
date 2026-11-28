package grpcapi

import (
	"context"

	gatewayv1 "omny.dev/proto/gateway/v1"

	"omny.dev/gateway/internal/jmx"
	"omny.dev/gateway/internal/snmp"
)

// GatewayServer реализует GatewayService через JMX- и SNMP-бэкенды.
type GatewayServer struct {
	gatewayv1.UnimplementedGatewayServiceServer
	jmx  jmx.Backend
	snmp snmp.Backend
}

func New(jmxBackend jmx.Backend, snmpBackend snmp.Backend) *GatewayServer {
	return &GatewayServer{jmx: jmxBackend, snmp: snmpBackend}
}

func (s *GatewayServer) CollectJMX(ctx context.Context, req *gatewayv1.JMXRequest) (*gatewayv1.JMXResponse, error) {
	return s.jmx.Collect(ctx, req)
}

func (s *GatewayServer) CollectSNMP(ctx context.Context, req *gatewayv1.SNMPRequest) (*gatewayv1.SNMPResponse, error) {
	return s.snmp.Collect(ctx, req)
}
