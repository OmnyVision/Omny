package proxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/status"

	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/config"
	"omny.dev/proxy/internal/model"
	"omny.dev/proxy/internal/poller"
	"omny.dev/proxy/internal/schedule"
	"omny.dev/proxy/internal/sender"
	"omny.dev/proxy/internal/spool"
	"omny.dev/proxy/internal/trapper"
)

// Обмен снимками и подтверждениями с сервером.
type configClient interface {
	GetConfig(context.Context, *pb.ProxyConfigRequest) (*pb.ProxyConfig, error)
}
type logClient interface {
	SendLogs(context.Context, string, string, []model.Entry) (*pb.SendDataResponse, error)
}
type metricClient interface {
	SendMetrics(context.Context, string, []model.Metric) (*pb.SendDataResponse, error)
}

type serverClient interface {
	configClient
	metricClient
	logClient
	Close()
}

func sendMetrics(ctx context.Context, client metricClient, part *spool.Batch) (*pb.SendDataResponse, error) {
	metrics, err := model.Metrics(part.Entries)
	if err != nil {
		return nil, err
	}
	return client.SendMetrics(ctx, part.ID, metrics)
}

const (
	logAttemptTimeout = 2 * time.Second
	logRetryInterval  = 5 * time.Second
	logFlushBudget    = 2 * logAttemptTimeout
)

type Proxy struct {
	cfg                   config.Config
	spool                 *spool.Spool
	sender                serverClient
	poller                *poller.Poller
	schedule              *schedule.Schedule
	trapper               *trapper.Trapper
	log                   zerolog.Logger
	mu                    sync.Mutex
	failures, lastSuccess int64
	pollFailures          int64

	// Owned by the flush loop.
	logRetry        logRetryPolicy
	logSegment      uint64
	logParts        []*spool.Batch
	reportedNoRoute bool
}

type Status struct {
	spool.Stats
	ConfigID     string `json:"config_id"`
	Missed       uint64 `json:"missed_polls"`
	SendFailures int64  `json:"send_failures"`
	LastSuccess  int64  `json:"last_success"`
	PollFailures int64  `json:"poll_failures"`
}

func New(cfg config.Config, log zerolog.Logger) (*Proxy, error) {
	if cfg.Name == "" || cfg.Spool.MaxSizeMB <= 0 {
		return nil, errors.New("proxy name and positive spool quota required")
	}
	tls, err := cfg.TLS.ClientTLSConfig()
	if err != nil {
		return nil, err
	}
	agentAccept, err := cfg.AgentTLS.Accept.ServerTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("agent accept TLS: %w", err)
	}
	agentConnect, err := cfg.AgentTLS.Connect.ClientTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("agent connect TLS: %w", err)
	}
	s, err := spool.Open(cfg.Spool.Path, int64(cfg.Spool.MaxSizeMB)<<20)
	if err != nil {
		return nil, err
	}
	if err := s.Bind(cfg.Name, cfg.Server); err != nil {
		s.Close()
		return nil, err
	}
	sched := schedule.New(cfg.Spool.Path+".snapshot", cfg.Name+"@"+cfg.Server)
	if err := sched.Restore(); err != nil {
		log.Warn().Err(err).Msg("saved proxy configuration unavailable")
	}
	snd := sender.New(cfg.Server, 5*time.Second)
	snd.SetTLSConfig(tls)
	pol := poller.New(3 * time.Second)
	pol.TLS = agentConnect
	tr := trapper.New(s, sched, log)
	tr.TLS = agentAccept
	return &Proxy{cfg: cfg, spool: s, sender: snd, poller: pol, schedule: sched, trapper: tr, log: log}, nil
}

func (p *Proxy) Close()               { p.sender.Close(); _ = p.spool.Close() }
func (p *Proxy) SpoolWritable() error { return p.spool.Writable() }
func (p *Proxy) Status() Status {
	version, missed := p.schedule.Status()
	st := p.spool.Stats()
	p.mu.Lock()
	defer p.mu.Unlock()
	return Status{st, version, missed, p.failures, p.lastSuccess, p.pollFailures}
}

func (p *Proxy) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	var workers, polls sync.WaitGroup
	loop := func(interval time.Duration, fn func()) {
		workers.Go(func() {
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for ctx.Err() == nil {
				fn()
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		})
	}
	loop(30*time.Second, func() {
		host, _ := os.Hostname()
		cfg, err := p.sender.GetConfig(ctx, &pb.ProxyConfigRequest{SupportsLogs: true, Name: p.cfg.Name, Hostname: host})
		if err == nil {
			err = p.schedule.Apply(cfg, time.Now())
		}
		if err != nil {
			p.log.Warn().Err(err).Msg("proxy configuration unavailable")
		}
	})
	loop(100*time.Millisecond, func() {
		for _, c := range p.schedule.Due(time.Now(), 8) {
			polls.Go(func() {
				defer p.schedule.Done(c.Item.Itemid)
				v, err := p.poller.Poll(ctx, c.Endpoint, c.Item)
				if err == nil {
					err = p.spool.Append(c.Entry(v))
				}
				if err != nil {
					p.mu.Lock()
					p.pollFailures++
					p.mu.Unlock()
					p.log.Warn().Err(err).Uint64("itemid", c.Item.Itemid).Msg("passive collection failed")
				}
			})
		}
	})
	loop(config.FlushInterval(p.cfg), func() {
		if err := p.flush(ctx); err != nil {
			p.mu.Lock()
			p.failures++
			p.mu.Unlock()
			p.log.Warn().Err(err).Msg("proxy delivery failed")
		}
	})
	err := p.trapper.Serve(ctx, p.cfg.TrapperListen)
	cancel()
	workers.Wait()
	polls.Wait()
	return err
}

func (p *Proxy) flush(ctx context.Context) error {
	if !p.schedule.SupportsResults() {
		return nil
	}
	seen := make(map[uint64]bool)
	queuedLogs := false
	var deliveryErr error
	for range 8 {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, err := p.spool.NextUnseen(seen)
		if err != nil {
			return err
		}
		if batch == nil {
			break
		}
		seen[batch.Segment] = true
		for _, part := range batch.Routes() {
			if part.IsLogs() {
				queuedLogs = true
				continue
			}
			ack, err := sendMetrics(ctx, p.sender, part)
			if err != nil {
				deliveryErr = err
				continue
			}
			if _, err := p.apply(part, ack); err != nil {
				return err
			}
		}
		if deliveryErr != nil {
			break
		}
	}
	return errors.Join(deliveryErr, p.flushLogs(ctx, queuedLogs))
}

func (p *Proxy) flushLogs(ctx context.Context, queuedLogs bool) error {
	deadline := time.Now().Add(logFlushBudget)
	seen := make(map[uint64]bool)
	if len(p.logParts) > 0 {
		seen[p.logSegment] = true
	}
	var retryErr error
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(retryErr, err)
		}
		addr := p.schedule.LogsAddress()
		now := time.Now()
		p.logRetry.useAddress(addr, now)
		if addr == "" {
			if queuedLogs && !p.reportedNoRoute {
				p.log.Warn().Msg("proxy logs queued without an OmnyLogs route")
				p.reportedNoRoute = true
			}
			break
		}
		p.reportedNoRoute = false
		attemptDeadline := now.Add(logAttemptTimeout)
		if now.Before(p.logRetry.endpointReadyAt) || attemptDeadline.After(deadline) {
			break
		}
		if len(p.logParts) == 0 {
			if len(seen) == 8 {
				break
			}
			batch, err := p.spool.NextAfter(p.logSegment, seen)
			if err != nil || batch == nil {
				return errors.Join(retryErr, err, ctx.Err())
			}
			p.logSegment = batch.Segment
			seen[p.logSegment] = true
			for _, part := range batch.Routes() {
				if part.IsLogs() {
					p.logParts = append(p.logParts, part)
				}
			}
			continue
		}
		part := p.logParts[0]
		key := assignmentOf(part)
		// Keep any parts beyond this pass's budget for the next pass.
		p.logParts[0] = nil
		p.logParts = p.logParts[1:]
		if !p.logRetry.ready(key, now) {
			continue
		}
		logCtx, cancel := context.WithDeadline(ctx, attemptDeadline)
		ack, err := p.sender.SendLogs(logCtx, addr, part.ID, part.Entries)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return errors.Join(retryErr, ctx.Err())
			}
			p.logRetry.transportFailed(time.Now())
			return errors.Join(retryErr, fmt.Errorf("OmnyLogs delivery failed (%s), retry delayed %s", status.Code(err), logRetryInterval))
		}
		applied, err := p.apply(part, ack)
		if err != nil {
			return errors.Join(retryErr, err)
		}
		p.logRetry.acknowledged(key, time.Now(), applied.Pending != 0)
		if applied.Pending != 0 && retryErr == nil {
			retryErr = fmt.Errorf("OmnyLogs assignment acknowledgement incomplete, retry delayed %s", logRetryInterval)
		}
	}
	return errors.Join(retryErr, ctx.Err())
}

func (p *Proxy) apply(part *spool.Batch, ack *pb.SendDataResponse) (spool.Applied, error) {
	applied, err := p.spool.ApplyResults(part, ack)
	if err == nil && applied.Stored > 0 {
		p.mu.Lock()
		p.lastSuccess = time.Now().Unix()
		p.mu.Unlock()
	}
	return applied, err
}
