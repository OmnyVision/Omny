package agent

import (
	"encoding/json"
	"errors"
	"net"
	"time"

	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

type obstruction struct {
	reason string
	since  time.Time
}

func (o *obstruction) update(reason string, now time.Time) {
	if reason == o.reason {
		return
	}
	*o = obstruction{reason, now}
}

func (s *Scheduler) observeFailure(kind, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == "log data" {
		s.logFailure.update(reason, time.Now())
	} else {
		s.metricFailure.update(reason, time.Now())
	}
}

func exchangeReason(err error) string {
	var n net.Error
	var syntax *json.SyntaxError
	var wrongType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &n) && n.Timeout():
		return "timeout"
	case errors.As(err, &syntax) || errors.As(err, &wrongType):
		return "invalid_ack"
	default:
		return "network"
	}
}

func ackReason(ack protocol.InfoResponse, sent int, err error) string {
	if err != nil {
		if ack.Response != "" && ack.Response != "success" {
			return "refused"
		}
		if !errors.Is(err, outbox.ErrInvalidACK) {
			return "storage_error"
		}
		return "invalid_ack"
	}
	reason := ""
	for _, r := range ack.Results {
		switch r.Status {
		case "retry":
			return "retry"
		case "":
			reason = "missing_results"
		case "rejected":
			if reason == "" {
				reason = "rejected"
			}
		}
	}
	if len(ack.Results) < sent {
		return "missing_results"
	}
	return reason
}

type StreamStatus struct {
	State      string   `json:"state"`
	Reason     string   `json:"reason"`
	Pending    int64    `json:"pending"`
	Bytes      int64    `json:"pending_bytes"`
	Oldest     *int64   `json:"oldest_age_sec"`
	LastACK    *int64   `json:"last_ack"`
	Scope      *string  `json:"ack_scope"`
	Latency    *int64   `json:"latency_ms"`
	Util       *float64 `json:"quota_used_pct"`
	Blocked    *int64   `json:"blocked_since"`
	Duration   int64    `json:"blocked_for_sec"`
	Stalled    bool     `json:"stalled"`
	RecentLoss string   `json:"recent_loss"`
}

type LogStatus struct {
	StreamStatus
	Collection    bool   `json:"collection_enabled"`
	Paused        int    `json:"paused_sources"`
	PauseReason   string `json:"pause_reason"`
	PauseDuration int64  `json:"pause_for_sec"`
}

type Diagnostics struct {
	DeliveryStatus
	Metrics StreamStatus `json:"metrics"`
	Logs    LogStatus    `json:"logs"`
	Util    *float64     `json:"quota_used_pct"`
	Latency *int64       `json:"delivery_latency_ms"`
}

func percentage(bytes, limit int64) *float64 {
	if limit == 0 {
		return nil
	}
	v := 100 * float64(bytes) / float64(limit)
	return &v
}

func elapsed(now, start time.Time) int64 {
	if start.IsZero() {
		return 0
	}
	return max(0, int64(now.Sub(start)/time.Second))
}

type streamInput struct {
	queue                 outbox.Stream
	limit                 int64
	headSince             time.Time
	route, failure, pause obstruction
	loss                  outbox.Incident
	disabled              string
}

const stallWindow = 2 * time.Minute

func describe(in streamInput, now time.Time) StreamStatus {
	q := in.queue
	st := StreamStatus{State: "idle", Pending: q.Count, Bytes: q.Bytes, Oldest: q.Age, LastACK: q.ACK, Latency: q.Latency, Util: percentage(q.Bytes, in.limit)}
	if q.ACK != nil {
		scope := "next_hop"
		st.Scope = &scope
	}
	if in.disabled != "" && q.Count == 0 {
		st.State, st.Reason = "disabled", in.disabled
		return st
	}
	if !in.loss.Last.IsZero() && now.Sub(in.loss.Last) < outbox.LossWindow {
		st.RecentLoss = in.loss.Reason
	}
	if q.Count > 0 {
		st.State = "pending"
		st.Stalled = !in.headSince.IsZero() && now.Sub(in.headSince) >= stallWindow
	}
	var blocked obstruction
	switch {
	case in.route.reason != "":
		blocked = in.route
	case q.Count > 0 && in.failure.reason != "":
		blocked = in.failure
	case in.pause.reason != "":
		blocked = in.pause
	case st.RecentLoss != "":
		blocked = obstruction{st.RecentLoss, in.loss.Since}
	case st.Stalled:
		blocked = obstruction{"stalled", in.headSince.Add(stallWindow)}
	default:
		return st
	}
	st.State, st.Reason = "degraded", blocked.reason
	if !blocked.since.IsZero() {
		sec := blocked.since.Unix()
		st.Blocked = &sec
		st.Duration = elapsed(now, blocked.since)
	}
	return st
}

type streamWatch struct {
	head  string
	since time.Time
	route obstruction
}

func (w *streamWatch) observe(q outbox.Stream, route string, now time.Time) {
	if w.head != q.Head {
		w.head, w.since = q.Head, now
	}
	w.route.update(route, now)
}

// DeliveryWatch is advanced only by the sampler. Readers work on a value copy.
type DeliveryWatch struct{ metrics, logs streamWatch }

func (s *Scheduler) Describe(w *DeliveryWatch, st outbox.Status, now time.Time) Diagnostics {
	s.mu.Lock()
	state, permit, mf, lf := s.state, s.permit, s.metricFailure, s.logFailure
	s.mu.Unlock()
	metricRoute, logRoute := state.Delivery, state.LogRoute
	if metricRoute == deliveryReady {
		metricRoute = ""
	}
	switch logRoute {
	case routeDirect, routeProxy:
		logRoute = ""
		ns, ok := protocol.ParseLogID(st.LogStream.Head)
		if ok && ns.Installation != "" && (state.LogRoute != routeDirect || !permitValid(permit, now) || ns != permit.Namespace) {
			logRoute = "waiting_for_permit"
		}
	case routeConflict:
		logRoute = state.LogRouteReason
	}
	w.metrics.observe(st.Metrics, metricRoute, now)
	w.logs.observe(st.LogStream, logRoute, now)
	m := streamInput{queue: st.Metrics, limit: st.QueueLimit, headSince: w.metrics.since, route: w.metrics.route, failure: mf, loss: st.Loss}
	l := streamInput{queue: st.LogStream, limit: st.LogLimit, headSince: w.logs.since, route: w.logs.route, failure: lf,
		pause: obstruction{st.PauseReason, st.PauseSince}, loss: st.SourceFailure}
	if st.LogSkip.Last.After(l.loss.Last) {
		l.loss = st.LogSkip
	}
	if !s.collectLogs {
		l.disabled = "collection_disabled"
	} else if !s.hasSources {
		l.disabled = "no_sources"
	}
	logs := LogStatus{StreamStatus: describe(l, now), Collection: s.collectLogs, Paused: st.PausedSources, PauseReason: st.PauseReason, PauseDuration: elapsed(now, st.PauseSince)}
	return Diagnostics{DeliveryStatus: state, Metrics: describe(m, now), Logs: logs, Util: percentage(st.Bytes, st.QueueLimit), Latency: st.Latency}
}
