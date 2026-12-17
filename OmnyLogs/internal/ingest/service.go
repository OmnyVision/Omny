package ingest

import (
	"bytes"
	"context"
	"errors"
	"expvar"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"omny.dev/logs/internal/snapshot"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
)

const MaxBytes = 1 << 20
const MaxRows = 1000
const Deadline = 15 * time.Second

var metrics = expvar.NewMap("log_ingest")

type Service struct {
	pb.UnimplementedLogsServiceServer
	DB          *pgxpool.Pool
	Control     pb.LogsControlClient
	Local       *snapshot.Reader
	snapshots   pb.AccessSnapshotsClient
	Adapter     string
	Slots       chan struct{}
	ownership   *proof
	deferClaims bool
}
type sample struct {
	entry  protocol.LogEntry
	hash   []byte
	result protocol.SampleResult
}

func prepare(batch, host string, entries []protocol.LogEntry, proxy bool) ([]sample, error) {
	if host == "" || strings.ContainsRune(host, 0) || entries == nil || len(entries) > MaxRows || batch != "" && !protocol.ValidSampleID(batch) || proxy && batch == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid batch")
	}
	seen := map[string]int{}
	out := make([]sample, 0, len(entries))
	for _, e := range entries {
		_, valid := protocol.ParseLogID(e.SampleID)
		if (e.SampleID == "") != (batch == "") || batch != "" && !valid {
			return nil, status.Error(codes.InvalidArgument, "invalid sample ID")
		}
		hash := protocol.ReceiptHash(protocol.LogFingerprint(host, e), -1)
		s := sample{entry: e, hash: hash, result: protocol.SampleResult{SampleID: e.SampleID}}
		if e.Host != "" && e.Host != host || proxy && e.Clock <= 0 {
			s.result.Status = "rejected"
			s.result.Reason = "source_mismatch"
		} else if e.NS < 0 || e.NS >= 1e9 || strings.ContainsRune(e.Message+e.Source+e.Severity, 0) {
			s.result.Status = "rejected"
			s.result.Reason = "invalid_log"
		}
		if i, ok := seen[e.SampleID]; e.SampleID != "" && ok {
			if !bytes.Equal(out[i].hash, hash) || s.result.Status != "" {
				out[i].result.Status = "rejected"
				out[i].result.Reason = "sample_id_conflict"
			}
			continue
		}
		seen[e.SampleID] = len(out)
		out = append(out, s)
	}
	return out, nil
}

type report struct {
	protocol.InfoResponse
	processed, failed int64
}

func finish(batch string, rows []sample) report {
	ack := protocol.InfoResponse{Response: "success", BatchID: batch}
	stored := 0
	for _, s := range rows {
		r := s.result
		if r.Status == "stored" {
			stored++
		}
		if batch != "" {
			ack.Results = append(ack.Results, r)
		} else if r.Status == "retry" {
			ack.Response = "failed"
		}
		metrics.Add(r.Status, 1)
	}
	ack.Info = fmt.Sprintf("processed: %d; failed: %d; total: %d", stored, len(rows)-stored, len(rows))
	return report{ack, int64(stored), int64(len(rows) - stored)}
}
func markPending(rows []sample, state, reason string) {
	for i := range rows {
		if rows[i].result.Status == "" {
			rows[i].result.Status = state
			rows[i].result.Reason = reason
		}
	}
}

// Apply an authoritative version without reviving a tombstone with an older resolve.
func applyHost(ctx context.Context, tx pgx.Tx, h *pb.Host) error {
	_, err := tx.Exec(ctx, `INSERT INTO log_hosts(hostid,revision,deleted) VALUES($1,$2,$3)
 ON CONFLICT(hostid) DO UPDATE SET revision=excluded.revision,deleted=excluded.deleted
 WHERE log_hosts.revision<excluded.revision`, h.Hostid, h.Revision, h.Deleted)
	return err
}
func (s *Service) write(ctx context.Context, source *pb.Source, batch string, entries []protocol.LogEntry) (report, error) {
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	rows, err := prepare(batch, source.Name, entries, source.Proxied)
	if err != nil {
		return report{}, err
	}
	host, err := s.Control.Resolve(ctx, source)
	if err != nil {
		state, reason := "retry", "assignment_unavailable"
		if status.Code(err) == codes.PermissionDenied {
			state, reason = "rejected", "source_mismatch"
		} else {
			metrics.Add("control_errors", 1)
		}
		markPending(rows, state, reason)
		return finish(batch, rows), nil
	}
	// Check committed IDs before claiming new IDs, including old entries after host deletion.
	var ids []string
	for _, r := range rows {
		if r.result.Status == "" && r.entry.SampleID != "" {
			ids = append(ids, r.entry.SampleID)
		}
	}
	known, err := readReceipts(ctx, s.DB, ids)
	if err != nil {
		metrics.Add("db_errors", 1)
		markPending(rows, "retry", "storage_unavailable")
		return finish(batch, rows), nil
	}
	// A receipt replay must not wait on the background queue.
	var key scope
	var reserved map[string]bool
	if len(known) < len(ids) && !host.Deleted && host.Hostid > 0 {
		lookup, stop := context.WithTimeout(ctx, time.Second)
		key, reserved, err = s.reservations(lookup, ids)
		stop()
		if err != nil {
			metrics.Add("claim_errors", 1)
			key = scope{}
			reserved = nil
		}
	}
	policy := s.ownership
	if policy != nil && policy.Scope != key {
		policy = nil
	}
	ids = ids[:0]
	var pending, legacy []int
	var scoped bool
	for i := range rows {
		r := &rows[i]
		if r.result.Status != "" {
			continue
		}
		id := r.entry.SampleID
		if receipt, ok := known[id]; ok {
			compare(r, receipt, source, host)
			continue
		}
		if host.Deleted || host.Hostid <= 0 {
			r.result.Status = "rejected"
			r.result.Reason = "unknown_host"
			continue
		}
		switch decide(id, policy, reserved) {
		case local:
			scoped = scoped || id != ""
			pending = append(pending, i)
		case uncertain:
			metrics.Add("activation_blocked", 1)
			r.result.Status = "retry"
			r.result.Reason = "ownership_unavailable"
		case conflict:
			r.result.Status = "rejected"
			r.result.Reason = "sample_id_conflict"
		case claimLegacy:
			ids = append(ids, id)
			legacy = append(legacy, i)
		}
	}
	if len(ids) > 0 {
		// Proxy grants only two seconds for the entire WriteProxy call.
		// Leave separate budgets for enqueue and commit if the RPC hangs.
		deadline, _ := ctx.Deadline()
		remaining := time.Until(deadline)
		commitBy := deadline.Add(-min(3*time.Second, remaining/3))
		claimBy := commitBy.Add(-min(time.Second, remaining/6))
		remote, stop := context.WithDeadline(ctx, claimBy)
		var claims map[string]bool
		if !s.deferClaims && remote.Err() == nil {
			claims, err = s.claim(remote, ids)
			if err != nil {
				metrics.Add("control_errors", 1)
			}
		}
		stop()
		if claims == nil {
			queue, cancelQueue := context.WithDeadline(ctx, commitBy)
			if err := s.enqueue(queue, ids, key); err != nil {
				metrics.Add("claim_errors", 1)
			}
			cancelQueue()
		}
		for _, i := range legacy {
			r := &rows[i].result
			switch {
			case claims == nil:
				r.Status = "retry"
				r.Reason = "control_unavailable"
			case claims[r.SampleID]:
				r.Status = "rejected"
				r.Reason = "sample_id_conflict"
			default:
				pending = append(pending, i)
			}
		}
	}
	if len(pending) > 0 {
		// Shared lock ordering prevents cross-batch deadlocks for overlapping IDs.
		sort.SliceStable(pending, func(i, j int) bool { return rows[pending[i]].entry.SampleID < rows[pending[j]].entry.SampleID })
		started := time.Now()
		results := make(map[int]protocol.SampleResult)
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit=on"); err != nil {
				return err
			}
			if err := applyHost(ctx, tx, host); err != nil {
				return err
			}
			if scoped {
				if err := checkScope(ctx, tx, key); err != nil {
					return err
				}
			}
			var completed []string
			var deleted bool
			if err := tx.QueryRow(ctx, "SELECT deleted FROM log_hosts WHERE hostid=$1 FOR SHARE", host.Hostid).Scan(&deleted); err != nil {
				return err
			}
			for _, i := range pending {
				r := rows[i]
				if r.result.Status != "" {
					continue
				}
				if deleted {
					r.result.Status = "rejected"
					r.result.Reason = "unknown_host"
					results[i] = r.result
					continue
				}
				if err := insert(ctx, tx, &r, source, host); err != nil {
					return err
				}
				results[i] = r.result
				if r.result.Status == "stored" && r.entry.SampleID != "" {
					completed = append(completed, r.entry.SampleID)
				}
			}
			if len(completed) > 0 {
				_, err := tx.Exec(ctx, "DELETE FROM log_claims WHERE sample_id=ANY($1)", completed)
				return err
			}
			return nil
		})
		metrics.Add("commit_us", time.Since(started).Microseconds())
		metrics.Add("commits_attempted", 1)
		if err != nil {
			metrics.Add("db_errors", 1)
			markPending(rows, "retry", "storage_unavailable")
		} else {
			for i, r := range results {
				rows[i].result = r
			}
		}
	}
	return finish(batch, rows), nil
}

type receipt struct {
	hash   []byte
	name   string
	hostid int64
}
type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func readReceipts(ctx context.Context, q queryer, ids []string) (map[string]receipt, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rs, err := q.Query(ctx, `SELECT sample_id,payload_hash,source_address->>'Host',(source_address->>'HostID')::bigint FROM log_receipts WHERE sample_id=ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[string]receipt{}
	for rs.Next() {
		var r receipt
		var id string
		if err := rs.Scan(&id, &r.hash, &r.name, &r.hostid); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rs.Err()
}
func compare(r *sample, old receipt, source *pb.Source, host *pb.Host) {
	if !bytes.Equal(r.hash, old.hash) || old.name != source.Name || source.Hostid != 0 && source.Hostid != old.hostid || host.Hostid != 0 && host.Hostid != old.hostid {
		r.result.Status = "rejected"
		r.result.Reason = "sample_id_conflict"
		return
	}
	r.result.Status = "stored"
	metrics.Add("duplicate", 1)
}
func insert(ctx context.Context, tx pgx.Tx, r *sample, source *pb.Source, h *pb.Host) error {
	e := r.entry
	if e.SampleID != "" {
		tag, err := tx.Exec(ctx, `INSERT INTO log_receipts(sample_id,payload_hash,source_address,value_type)
 VALUES($1,$2,jsonb_build_object('Host',$3::text,'HostID',$4::bigint,'Key','','ItemID',0),-1) ON CONFLICT DO NOTHING`, e.SampleID, r.hash, source.Name, h.Hostid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			old, err := readReceipts(ctx, tx, []string{e.SampleID})
			if err != nil {
				return err
			}
			v, ok := old[e.SampleID]
			if !ok {
				return errors.New("missing concurrent receipt")
			}
			compare(r, v, source, h)
			return nil
		}
	}
	if e.Clock == 0 {
		e.Clock = time.Now().Unix()
	}
	_, err := tx.Exec(ctx, `INSERT INTO vm_logs(hostid,source,clock,ns,severity,message,sample_id) VALUES($1,$2,$3,$4,$5,$6,nullif($7,''))`, h.Hostid, e.Source, e.Clock, e.NS, e.Severity, e.Message, e.SampleID)
	if err == nil {
		r.result.Status = "stored"
	}
	return err
}
func (s *Service) Exists(ctx context.Context, id uint64) (bool, error) {
	if id > math.MaxInt64 {
		return false, nil
	}
	h, err := s.Control.Lookup(ctx, &pb.HostKey{Hostid: int64(id)})
	if err != nil {
		metrics.Add("control_errors", 1)
		return false, err
	}
	return !h.Deleted && h.Hostid == int64(id), nil
}
