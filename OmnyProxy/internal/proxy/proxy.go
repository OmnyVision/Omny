package proxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/rs/zerolog"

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
type serverClient interface {
	GetConfig(context.Context, *pb.ProxyConfigRequest) (*pb.ProxyConfig, error)
	SendLogs(context.Context, string, string, []model.Entry) (*pb.SendDataResponse, error)
	SendEntries(context.Context, string, []model.Entry) (*pb.SendDataResponse, error)
	Close()
}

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
	for range 8 {
		batch, err := p.spool.Next()
		if err != nil || batch == nil {
			return err
		}
		if seen[batch.Segment] {
			break
		}
		seen[batch.Segment] = true
		addr := p.schedule.LogsAddress()
		parts := []*spool.Batch{batch}
		if addr != "" {
			parts = batch.Routes()
		}
		var deliveryErr error
		for _, part := range parts {
			send := p.sender.SendEntries
			if addr != "" && part.Entries[0].Log != nil {
				send = func(ctx context.Context, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
					return p.sender.SendLogs(ctx, addr, id, entries)
				}
			}
			ack, sendErr := send(ctx, part.ID, part.Entries)
			if sendErr != nil {
				deliveryErr = errors.Join(deliveryErr, sendErr)
				continue
			}
			if err = p.spool.Apply(part, ack); err != nil {
				return err
			}
			for _, r := range ack.Results {
				if r.Status == pb.SampleResult_stored {
					p.mu.Lock()
					p.lastSuccess = time.Now().Unix()
					p.mu.Unlock()
					break
				}
			}
		}
		if deliveryErr != nil {
			return deliveryErr
		}
	}
	return nil
}
