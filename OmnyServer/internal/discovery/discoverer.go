package discovery

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Discoverer выполняет сетевое обнаружение и авторегистрацию.
type Discoverer struct {
	store    store.Store
	log      zerolog.Logger
	interval time.Duration
	timeout  time.Duration
}

func NewDiscoverer(st store.Store, log zerolog.Logger) *Discoverer {
	return &Discoverer{store: st, log: log, interval: time.Minute, timeout: 2 * time.Second}
}

// Run периодически сканирует правила обнаружения, пока не будет отменён ctx.
func (d *Discoverer) Run(ctx context.Context) {
	d.scan(ctx) // первый проход сразу, без ожидания тикера
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.scan(ctx)
		}
	}
}

func (d *Discoverer) scan(ctx context.Context) {
	rules, err := d.store.ListDiscoveryRules(ctx)
	if err != nil {
		d.log.Error().Err(err).Msg("list discovery rules")
		return
	}
	for _, rule := range rules {
		if rule.Status != 0 {
			continue
		}
		d.scanRule(ctx, rule)
	}
}

func (d *Discoverer) scanRule(ctx context.Context, rule model.DiscoveryRule) {
	ips, err := ParseIPRange(rule.IPRange)
	if err != nil {
		d.log.Error().Err(err).Str("rule", rule.Name).Msg("parse ip range")
		return
	}
	for _, ip := range ips {
		up := tcpCheck(ip, "10050", d.timeout)
		if err := d.store.UpsertDiscoveredHost(ctx, rule.DRuleID, ip, up); err != nil {
			d.log.Error().Err(err).Msg("upsert discovered host")
		}
	}
}

func tcpCheck(host, port string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// AutoRegister обрабатывает запрос "active checks" от активного агента.
// Если хост не существует и его метаданные подходят под правило, создаёт хост
// и привязывает шаблон правила. Возвращает хост (возможно, новый).
func (d *Discoverer) AutoRegister(ctx context.Context, hostname, metadata string) (model.Host, bool, error) {
	// Хост уже существует?
	hosts, err := d.store.ListHosts(ctx)
	if err != nil {
		return model.Host{}, false, err
	}
	for _, h := range hosts {
		if h.Name == hostname {
			return h, false, nil
		}
	}

	rules, err := d.store.ListAutoRegRules(ctx)
	if err != nil {
		return model.Host{}, false, err
	}

	for _, rule := range rules {
		if !metadataMatches(rule.HostMetadata, metadata) {
			continue
		}
		host, err := d.store.CreateHost(ctx, model.Host{Name: hostname, VisibleName: hostname, Status: 0})
		if err != nil {
			return model.Host{}, false, err
		}
		if rule.HostTemplateID != nil {
			if err := d.store.LinkTemplate(ctx, host.HostID, *rule.HostTemplateID); err != nil {
				d.log.Error().Err(err).Msg("link template")
			}
		}
		d.log.Info().Str("host", hostname).Str("metadata", metadata).Msg("host auto-registered")
		return host, true, nil
	}
	return model.Host{}, false, nil
}

// metadataMatches проверяет, удовлетворяют ли метаданные агента правилу.
// Метаданные правила — это список обязательных токенов, разделённых пробелами.
func metadataMatches(rule, metadata string) bool {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return false
	}
	metaTokens := strings.Fields(strings.ToLower(metadata))
	for _, token := range strings.Fields(strings.ToLower(rule)) {
		found := false
		for _, m := range metaTokens {
			if m == token {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
