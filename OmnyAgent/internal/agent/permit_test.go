package agent

import (
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
)

func TestDirectLogPermit(t *testing.T) {
	ns := protocol.LogNamespace{Installation: strings.Repeat("a", 32), Generation: strings.Repeat("b", 32)}
	s := Scheduler{autonomous: true, state: DeliveryStatus{LogRoute: routeDirect}, permit: protocol.LogPermit{Namespace: ns, Until: time.Now().Add(time.Minute).UnixMilli()}}
	first := s.logID()
	if got, ok := protocol.ParseLogID(first); !ok || got != ns || first == s.logID() {
		t.Fatal("invalid log ID")
	}
	s.state.LogRoute = routeProxy
	if !protocol.ValidSampleID(s.logID()) {
		t.Fatal("issued on proxy")
	}
	s.state.LogRoute = routeDirect
	s.permit.Until = time.Now().Add(2 * time.Second).UnixMilli()
	if !protocol.ValidSampleID(s.logID()) {
		t.Fatal("expired")
	}
}
