package snmptrap

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
	"github.com/rs/zerolog"
	bolt "go.etcd.io/bbolt"
	"omny.dev/gateway/internal/config"
	"omny.dev/pkg/protocol"
)

type rule struct {
	config.Rule
	prefix netip.Prefix
	exact  bool
}

var oidPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

func normalizeOID(s string) (string, bool) {
	s = strings.TrimPrefix(s, ".")
	if !oidPattern.MatchString(s) {
		return "", false
	}
	parts := strings.Split(s, ".")
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return "", false
		}
		parts[i] = strconv.FormatUint(v, 10)
	}
	return strings.Join(parts, "."), true
}

func compile(rules []config.Rule) ([]rule, error) {
	var out []rule
	type identity struct {
		prefix netip.Prefix
		exact  bool
		oid    string
	}
	seen := map[identity]bool{}
	for _, r := range rules {
		ip, err := netip.ParseAddr(r.Source)
		exact := err == nil
		var prefix netip.Prefix
		if exact {
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		} else {
			prefix, err = netip.ParsePrefix(r.Source)
			if err != nil {
				return nil, fmt.Errorf("invalid trap source %q", r.Source)
			}
			prefix = prefix.Masked()
		}
		oid, ok := normalizeOID(r.OID)
		if !ok || strings.TrimSpace(r.Host) == "" || strings.TrimSpace(r.Key) == "" {
			return nil, fmt.Errorf("invalid trap destination or OID for %s", r.Source)
		}
		switch r.Type {
		case "uint", "float", "string":
		default:
			return nil, fmt.Errorf("invalid trap type %q", r.Type)
		}
		id := identity{prefix, exact, oid}
		if seen[id] {
			return nil, fmt.Errorf("ambiguous trap rule for %s %s", r.Source, oid)
		}
		seen[id] = true
		r.OID = oid
		out = append(out, rule{r, prefix, exact})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].exact != out[j].exact {
			return out[i].exact
		}
		return out[i].prefix.Bits() > out[j].prefix.Bits()
	})
	return out, nil
}

type counters struct {
	Datagrams, Matched, UnknownSource, UnknownOID, TypeError, Overflow, StorageError, TransportError, Retry, Rejected, Stored atomic.Uint64
}
type Forwarder struct {
	cfg   config.Traps
	rules []rule
	db    *bolt.DB
	tls   *tls.Config
	log   zerolog.Logger
	stats counters
	wake  chan struct{}
}
type record struct {
	Source, OID string
	Sample      protocol.SenderData
}

var bucket = []byte("pending")

func Open(cfg config.Traps, log zerolog.Logger) (*Forwarder, error) {
	rules, err := compile(cfg.Rules)
	if err != nil {
		return nil, err
	}
	f := &Forwarder{cfg: cfg, rules: rules, log: log, wake: make(chan struct{}, 1)}
	// With no configured rules a fresh installation only counts datagrams.
	if len(rules) == 0 {
		if _, err := os.Stat(cfg.Path); errors.Is(err, os.ErrNotExist) || cfg.Path == "" {
			return f, nil
		}
	}
	if cfg.Capacity <= 0 || cfg.Path == "" {
		return nil, errors.New("invalid trap queue configuration")
	}
	host, port, err := net.SplitHostPort(cfg.Server)
	n, e := strconv.Atoi(port)
	if err != nil || e != nil || host == "" || n < 1 || n > 65535 {
		return nil, errors.New("invalid traps.server")
	}
	f.tls, err = cfg.TLS.ClientTLSConfig()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(cfg.Path), 0700); err != nil {
		return nil, err
	}
	f.db, err = bolt.Open(cfg.Path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	err = f.db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucketIfNotExists(bucket); return err })
	if err != nil {
		f.db.Close()
		return nil, err
	}
	return f, nil
}
func (f *Forwarder) Close() error {
	if f.db != nil {
		return f.db.Close()
	}
	return nil
}

func convert(v gosnmp.SnmpPDU, kind string) (string, bool) {
	var s string
	switch v.Type {
	case gosnmp.OctetString:
		data, ok := v.Value.([]byte)
		if !ok || !utf8.Valid(data) {
			return "", false
		}
		s = string(data)
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Counter64, gosnmp.Gauge32, gosnmp.TimeTicks, gosnmp.Uinteger32, gosnmp.OpaqueFloat, gosnmp.OpaqueDouble, gosnmp.IPAddress, gosnmp.ObjectIdentifier:
		s = fmt.Sprint(v.Value)
	default:
		return "", false
	}
	switch kind {
	case "uint":
		n, err := strconv.ParseUint(s, 10, 64)
		return strconv.FormatUint(n, 10), err == nil
	case "float":
		n, err := strconv.ParseFloat(s, 64)
		return strconv.FormatFloat(n, 'g', -1, 64), err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	default:
		return s, true
	}
}

var errFull = errors.New("trap queue full")

func (f *Forwarder) Handle(packet *gosnmp.SnmpPacket, addr *net.UDPAddr) {
	f.stats.Datagrams.Add(1)
	ip := addr.AddrPort().Addr().Unmap()
	now := time.Now()
	var matches []rule
	for _, r := range f.rules {
		if r.prefix.Contains(ip) {
			matches = append(matches, r)
		}
	}
	if len(matches) == 0 {
		f.stats.UnknownSource.Add(1)
		return
	}
	for _, v := range packet.Variables {
		oid, _ := normalizeOID(v.Name)
		var target *rule
		for i := range matches {
			if matches[i].OID == oid {
				target = &matches[i]
				break
			}
		}
		if target == nil {
			f.stats.UnknownOID.Add(1)
			continue
		}
		f.stats.Matched.Add(1)
		value, ok := convert(v, target.Type)
		if !ok {
			f.stats.TypeError.Add(1)
			continue
		}
		id := rand.Text()
		data := record{Source: ip.String(), OID: v.Name, Sample: protocol.SenderData{SampleID: id, Host: target.Host, Key: target.Key, Clock: now.Unix(), NS: int64(now.Nanosecond()), Value: value}}
		payload, err := json.Marshal(data)
		if err == nil {
			err = f.db.Update(func(tx *bolt.Tx) error {
				b := tx.Bucket(bucket)
				if b.Stats().KeyN >= f.cfg.Capacity {
					return errFull
				}
				seq, err := b.NextSequence()
				if err != nil {
					return err
				}
				return b.Put(binary.BigEndian.AppendUint64(nil, seq), payload)
			})
		}
		switch {
		case errors.Is(err, errFull):
			f.stats.Overflow.Add(1)
		case err != nil:
			f.stats.StorageError.Add(1)
			f.log.Error().Err(err).Msg("trap enqueue failed")
		default:
			select {
			case f.wake <- struct{}{}:
			default:
			}
		}
	}
}

func (f *Forwarder) send(ctx context.Context, s protocol.SenderData) (protocol.SampleResult, error) {
	var conn net.Conn
	var err error
	dial := net.Dialer{Timeout: 3 * time.Second}
	if f.tls != nil {
		d := tls.Dialer{NetDialer: &dial, Config: f.tls}
		conn, err = d.DialContext(ctx, "tcp", f.cfg.Server)
	} else {
		conn, err = dial.DialContext(ctx, "tcp", f.cfg.Server)
	}
	if err != nil {
		return protocol.SampleResult{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return protocol.SampleResult{}, err
	}
	request := protocol.SenderDataRequest{Request: "sender data", BatchID: s.SampleID, Data: []protocol.SenderData{s}}
	if err = json.NewEncoder(conn).Encode(request); err != nil {
		return protocol.SampleResult{}, err
	}
	data, err := protocol.Line.Read(conn, 65536)
	if err != nil {
		return protocol.SampleResult{}, err
	}
	var ack protocol.InfoResponse
	if json.Unmarshal(data, &ack) != nil || ack.Response != "success" || ack.BatchID != s.SampleID || len(ack.Results) != 1 || ack.Results[0].SampleID != s.SampleID {
		return protocol.SampleResult{}, errors.New("invalid trapper acknowledgement")
	}
	return ack.Results[0], nil
}

func (f *Forwarder) Run(ctx context.Context) {
	if f.db == nil {
		return
	}
	for ctx.Err() == nil {
		var key []byte
		var r record
		err := f.db.View(func(tx *bolt.Tx) error {
			k, v := tx.Bucket(bucket).Cursor().First()
			if k == nil {
				return nil
			}
			key = append(key, k...)
			return json.Unmarshal(v, &r)
		})
		if err != nil {
			f.stats.StorageError.Add(1)
			f.log.Error().Err(err).Msg("trap queue read failed")
		} else if key == nil {
			select {
			case <-ctx.Done():
				return
			case <-f.wake:
			}
			continue
		} else {
			result, err := f.send(ctx, r.Sample)
			if err != nil {
				f.stats.TransportError.Add(1)
			} else if result.Status == "stored" || result.Status == "rejected" {
				err = f.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bucket).Delete(key) })
				if err == nil {
					if result.Status == "stored" {
						f.stats.Stored.Add(1)
					} else {
						f.stats.Rejected.Add(1)
						f.log.Warn().Str("source", r.Source).Str("oid", r.OID).Str("sample_id", r.Sample.SampleID).Str("reason", result.Reason).Msg("trap rejected")
					}
					continue
				}
				f.stats.StorageError.Add(1)
			} else {
				f.stats.Retry.Add(1)
				// A temporarily unavailable item must not block the other destinations.
				if err := f.db.Update(func(tx *bolt.Tx) error {
					b := tx.Bucket(bucket)
					seq, err := b.NextSequence()
					if err != nil {
						return err
					}
					if err = b.Put(binary.BigEndian.AppendUint64(nil, seq), b.Get(key)); err != nil {
						return err
					}
					return b.Delete(key)
				}); err != nil {
					f.stats.StorageError.Add(1)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (f *Forwarder) Metrics(w http.ResponseWriter, _ *http.Request) {
	s := &f.stats
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	for name, c := range map[string]*atomic.Uint64{"datagrams": &s.Datagrams, "matched": &s.Matched, "unknown_source": &s.UnknownSource, "unknown_oid": &s.UnknownOID, "type_error": &s.TypeError, "overflow": &s.Overflow, "storage_error": &s.StorageError, "transport_error": &s.TransportError, "retry": &s.Retry, "rejected": &s.Rejected, "stored": &s.Stored} {
		fmt.Fprintf(w, "omny_gateway_traps_%s_total %d\n", name, c.Load())
	}
}
