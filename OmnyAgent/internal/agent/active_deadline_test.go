//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/plugin"

	"omny.dev/pkg/protocol"
)

type deadlineProbe struct{ deadline chan time.Duration }

func (*deadlineProbe) Keys() []string { return []string{"test.deadline"} }
func (p *deadlineProbe) Execute(ctx context.Context, _ string, _ []string) (string, error) {
	d, ok := ctx.Deadline()
	if !ok {
		p.deadline <- 0
	} else {
		p.deadline <- time.Until(d)
	}
	return "1", nil
}

func TestReviewActiveCheckHasTimeout(t *testing.T) {
	cfg := routeConfig()
	cfg.Timeout = 1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q, closeQ := openQueue(t, ":memory:")
	defer closeQ()
	p := &deadlineProbe{make(chan time.Duration, 1)}
	s := testScheduler(t, plugin.NewRegistry(p), cfg, zerolog.Nop(), q)
	err := s.applyChecks(ctx, protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, Data: []protocol.ActiveCheckItem{{Key: "test.deadline", Delay: "1"}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	s.collect(ctx)
	select {
	case d := <-p.deadline:
		if d <= 0 || d > time.Second {
			t.Errorf("Timeout=1, active plugin deadline=%v (zero means absent)", d)
		}
	case <-time.After(time.Second):
		t.Fatal("plugin did not run")
	}
}
