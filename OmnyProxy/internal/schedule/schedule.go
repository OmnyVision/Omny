package schedule

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/durable"
	"omny.dev/proxy/internal/model"
)

type Check struct {
	Host     string
	HostID   uint64
	Version  string
	Endpoint string
	Item     *pb.ProxyItem
	interval time.Duration
	next     time.Time
}

func (c Check) Entry(v model.Value) model.Entry {
	v.ItemID = c.Item.Itemid
	if v.SampleID == "" {
		v.SampleID = model.NewID()
	}
	return model.Entry{Host: c.Host, HostID: c.HostID, ConfigID: c.Version, Value: v}
}

type snapshot struct {
	Name   string
	Config *pb.ProxyConfig
}

type Schedule struct {
	applyMu             sync.Mutex
	mu                  sync.Mutex
	path, name, version string
	passive             map[uint64]Check
	busy                map[uint64]bool
	activeByID          map[uint64]Check
	active              map[string]map[string]Check
	missed              uint64
	logHosts            map[string]uint64
	logsAddress         string
	capable             bool
}

func New(path, name string) *Schedule {
	return &Schedule{path: path, name: name, busy: make(map[uint64]bool)}
}

func (s *Schedule) Restore() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var disk snapshot
	if err = json.Unmarshal(b, &disk); err != nil {
		return err
	}
	if disk.Name != s.name {
		return errors.New("snapshot belongs to another proxy")
	}
	return s.apply(disk.Config, time.Now(), false)
}

func (s *Schedule) Apply(cfg *pb.ProxyConfig, now time.Time) error { return s.apply(cfg, now, true) }
func (s *Schedule) apply(cfg *pb.ProxyConfig, now time.Time, save bool) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if addr := cfg.GetLogsAddress(); addr != "" && !protocol.ValidLogAddress(addr) {
		return errors.New("invalid log receiver address")
	}
	hosts, err := json.Marshal(cfg.GetHosts())
	if err != nil {
		return err
	}
	sum := sha256.Sum256(hosts)
	if cfg.GetConfigId() != fmt.Sprintf("%x", sum[:8]) {
		return errors.New("invalid configuration digest")
	}
	s.mu.Lock()
	same := s.version == cfg.ConfigId && s.capable == cfg.SupportsSampleResults && s.logsAddress == cfg.LogsAddress
	s.mu.Unlock()
	if same {
		return nil
	}
	activeByID := make(map[uint64]Check)
	active := make(map[string]map[string]Check)
	passive := make(map[uint64]Check)
	ids := make(map[uint64]bool)
	logHosts := map[string]uint64{}
	hostsSeen := make(map[uint64]bool)
	for _, h := range cfg.Hosts {
		if h.GetHostid() == 0 || h.Name == "" || active[h.Name] != nil || hostsSeen[h.Hostid] {
			return errors.New("invalid proxy host")
		}
		hostsSeen[h.Hostid] = true
		if h.AcceptsLogs {
			logHosts[h.Name] = h.Hostid
		}
		active[h.Name] = make(map[string]Check)
		keys := make(map[string]bool)
		for _, it := range h.Items {
			if it.GetItemid() == 0 || it.Key == "" || ids[it.Itemid] || keys[it.Key] {
				return errors.New("invalid proxy item")
			}
			ids[it.Itemid] = true
			keys[it.Key] = true
			delay := it.Delay
			if _, err := strconv.ParseUint(delay, 10, 32); err == nil {
				delay += "s"
			}
			interval, err := time.ParseDuration(delay)
			if err != nil || interval <= 0 {
				return fmt.Errorf("invalid delay for item %d", it.Itemid)
			}
			c := Check{Host: h.Name, HostID: h.Hostid, Version: cfg.ConfigId, Item: it, interval: interval, next: now}
			if it.Type == 0 {
				var params struct {
					Endpoint string `json:"agent_endpoint"`
				}
				if err := json.Unmarshal([]byte(it.Params), &params); err != nil {
					return err
				}
				host, port, err := net.SplitHostPort(params.Endpoint)
				n, numErr := strconv.ParseUint(port, 10, 16)
				if err != nil || host == "" || numErr != nil || n == 0 {
					return errors.New("invalid agent endpoint")
				}
				c.Endpoint = params.Endpoint
			}
			switch it.Type {
			case 0:
				passive[it.Itemid] = c
			case 7:
				active[h.Name][it.Key] = c
				activeByID[it.Itemid] = c
			default:
				return fmt.Errorf("unsupported item %d", it.Itemid)
			}
		}
	}
	if save {
		b, err := json.Marshal(snapshot{s.name, cfg})
		if err != nil {
			return err
		}
		if err = durable.Replace(s.path, func(w io.Writer) error { _, err := io.Copy(w, bytes.NewReader(b)); return err }); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range passive {
		if old, ok := s.passive[id]; ok {
			c.next = old.next
			if old.interval != c.interval {
				c.next = now.Add(c.interval)
			}
			passive[id] = c
		}
	}
	s.logsAddress = cfg.LogsAddress
	s.version = cfg.ConfigId
	s.capable = cfg.SupportsSampleResults
	s.logHosts = logHosts
	s.active = active
	s.activeByID = activeByID
	s.passive = passive
	return nil
}

func (s *Schedule) Status() (string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version, s.missed
}

func (s *Schedule) Active(host string) ([]protocol.ActiveCheckItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]protocol.ActiveCheckItem, 0, len(s.active[host]))
	for _, c := range s.active[host] {
		items = append(items, protocol.ActiveCheckItem{ItemID: c.Item.Itemid, Key: c.Item.Key, Delay: c.Item.Delay})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	return items, s.version != ""
}

func (s *Schedule) Lookup(host, key string) (Check, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.active[host][key]
	return c, ok
}

func (s *Schedule) LookupActiveID(host string, id uint64) (Check, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.activeByID[id]
	return c, ok && host != "" && c.Host == host
}

func (s *Schedule) Due(now time.Time, limit int) []Check {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []Check
	for id, c := range s.passive {
		if !s.busy[id] && !c.next.After(now) {
			due = append(due, c)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].next.Equal(due[j].next) {
			return due[i].Item.Itemid < due[j].Item.Itemid
		}
		return due[i].next.Before(due[j].next)
	})
	due = due[:min(len(due), max(0, limit-len(s.busy)))]
	for _, c := range due {
		id := c.Item.Itemid
		s.busy[id] = true
		s.missed += uint64(now.Sub(c.next) / c.interval)
		c.next = now.Add(c.interval)
		s.passive[id] = c
	}
	return due
}

func (s *Schedule) Done(id uint64) { s.mu.Lock(); defer s.mu.Unlock(); delete(s.busy, id) }

func (s *Schedule) SupportsResults() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.capable }

func (s *Schedule) LogHost(name string) (id uint64, version string, assigned, routed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.logHosts[name]
	return id, s.version, ok && s.capable, s.logsAddress != ""
}

func (s *Schedule) LogsAddress() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logsAddress
}
