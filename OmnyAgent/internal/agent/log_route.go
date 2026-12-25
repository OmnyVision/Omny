package agent

import (
	"time"

	"omny.dev/pkg/protocol"
)

const (
	waitingForSchedule = "waiting_for_schedule"
	waitingForSamples  = "waiting_for_sample_results"
	deliveryReady      = "ready"
	routeConflict      = "conflict"
	routeDirect        = "direct"
	routeProxy         = "proxy"
)

// DeliveryStatus describes metric and log delivery under a single active schedule.
type DeliveryStatus struct {
	Delivery       string `json:"delivery"`
	LogRoute       string `json:"log_route"`
	LogRouteReason string `json:"log_route_reason"`
}

func logRoute(resp protocol.ActiveChecksResponse, local string, hasDirect bool) DeliveryStatus {
	if !resp.SupportsSampleResults {
		return DeliveryStatus{Delivery: waitingForSamples, LogRoute: waitingForSamples}
	}
	state := DeliveryStatus{Delivery: deliveryReady}
	switch {
	case !resp.SupportsLogResults:
		state.LogRoute = "unsupported"
	case resp.LogsAddress == "":
		state.LogRoute = routeProxy
	case local == "":
		state.LogRoute, state.LogRouteReason = routeConflict, "missing_local_address"
	case resp.LogsAddress != local:
		state.LogRoute, state.LogRouteReason = routeConflict, "address_mismatch"
	case !hasDirect:
		state.LogRoute, state.LogRouteReason = routeConflict, "direct_transport_unavailable"
	default:
		state.LogRoute = routeDirect
	}
	return state
}

func (s *Scheduler) DeliveryStatus() DeliveryStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

type deliveryAdmission struct {
	route, prefix string
}

// Read the transport and permitted namespace under the same schedule lock.
// An empty prefix admits only ordinary IDs.
func (s *Scheduler) transport(kind string) (func(any, any) error, deliveryAdmission) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case "agent data":
		if s.state.Delivery == deliveryReady {
			return s.exchange, deliveryAdmission{route: deliveryReady}
		}
	case "log data":
		switch s.state.LogRoute {
		case routeDirect:
			if permitValid(s.permit, time.Now()) {
				return s.exchangeLogs, deliveryAdmission{routeDirect, prefix(s.permit.Namespace)}
			}
			return s.exchangeLogs, deliveryAdmission{route: routeDirect}
		case routeProxy:
			return s.exchange, deliveryAdmission{route: routeProxy}
		}
	}
	return nil, deliveryAdmission{}
}
