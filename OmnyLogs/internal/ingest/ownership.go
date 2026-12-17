package ingest

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
)

type scope struct {
	Origin              string
	Authority, Transfer int64
}

// No production issuer in IS-34. Only the paired database test constructs a proof.
type proof struct {
	Namespace protocol.LogNamespace
	Scope     scope
}

const (
	claimTimeout  = 3 * time.Second
	queueTimeout  = time.Second
	claimCapacity = 50000
)

type claimState uint8

const (
	unresolved claimState = iota
	logOwner
	metricOwner
)

type claims map[string]claimState

type decision int

const (
	claimLegacy decision = iota
	local
	conflict
	uncertain
)

func decide(id string, p *proof, reserved claims) decision {
	if id == "" {
		return local
	}
	ns, valid := protocol.ParseLogID(id)
	if !valid {
		return conflict
	}
	if ns.Installation != "" {
		if p == nil {
			return uncertain
		}
		if p.Namespace != ns {
			return conflict
		}
		return local
	}
	switch reserved[id] {
	case metricOwner:
		return conflict
	case logOwner:
		return local
	}
	return claimLegacy
}

func (s *Service) claim(ctx context.Context, ids []string) (claims, error) {
	ctx, cancel := context.WithTimeout(ctx, claimTimeout)
	defer cancel()
	resp, err := s.Control.ClaimLogIDs(ctx, &pb.IDs{Ids: ids})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("missing claim response")
	}
	result := make(claims, len(ids))
	for _, id := range ids {
		result[id] = logOwner
	}
	for _, id := range resp.Ids {
		if result[id] != logOwner {
			return nil, errors.New("invalid conflict list")
		}
		result[id] = metricOwner
	}
	return result, nil
}

func (s *Service) reservations(ctx context.Context, ids []string) (scope, claims, error) {
	var key scope
	rs, err := s.DB.Query(ctx, `SELECT s.origin,s.epoch,s.transfer_epoch,coalesce(c.sample_id,''),coalesce(c.conflict,false)
 FROM log_claim_scope s LEFT JOIN log_claims c ON (c.origin,c.epoch,c.transfer_epoch)=(s.origin,s.epoch,s.transfer_epoch)
 AND c.sample_id=ANY($1) AND c.conflict IS NOT NULL AND c.expires>now()`, ids)
	if err != nil {
		return key, nil, err
	}
	defer rs.Close()
	found := claims{}
	for rs.Next() {
		var id string
		var other bool
		if err := rs.Scan(&key.Origin, &key.Authority, &key.Transfer, &id, &other); err != nil {
			return scope{}, nil, err
		}
		if id != "" {
			found[id] = logOwner
			if other {
				found[id] = metricOwner
			}
		}
	}
	return key, found, rs.Err()
}

func checkScope(ctx context.Context, tx pgx.Tx, key scope) error {
	// applyHost has already locked the transfer gate via its statement trigger.
	var actual scope
	if err := tx.QueryRow(ctx, `SELECT origin,epoch,transfer_epoch
 FROM logs_access CROSS JOIN logs_access_source
 WHERE singleton AND NOT paused AND observed_transfer=transfer_epoch
 AND (expected_origin IS NULL OR expected_origin=origin) FOR SHARE OF logs_access`).Scan(&actual.Origin, &actual.Authority, &actual.Transfer); err != nil {
		return err
	}
	if key != actual {
		return errors.New("claim authority changed")
	}
	return nil
}

var errClaimQuota = errors.New("claim queue full")

func (s *Service) enqueue(ctx context.Context, ids []string, key scope) error {
	if key.Origin == "" {
		return errors.New("no confirmed authority")
	}
	ctx, cancel := context.WithTimeout(ctx, queueTimeout)
	defer cancel()
	var refused int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(684551016)"); err != nil {
			return err
		}
		// The statement trigger acquires the gate. Recheck the authority before
		// committing any refreshed keys. Active leases in this scope are untouched.
		if _, err := tx.Exec(ctx, `UPDATE log_claims SET origin=$2,epoch=$3,transfer_epoch=$4,
 conflict=NULL,attempts=0,due=now(),lease=NULL,expires=now()+interval '24 hours'
 WHERE sample_id=ANY($1) AND (expires<=now() OR
 (origin,epoch,transfer_epoch) IS DISTINCT FROM ($2::text,$3::bigint,$4::bigint))`,
			ids, key.Origin, key.Authority, key.Transfer); err != nil {
			return err
		}
		if err := checkScope(ctx, tx, key); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `WITH missing AS (
 SELECT DISTINCT id FROM unnest($1::text[]) ids(id)
 WHERE NOT EXISTS(SELECT FROM log_claims WHERE sample_id=id)
 ), added AS (
 INSERT INTO log_claims(sample_id,origin,epoch,transfer_epoch)
 SELECT id,$2,$3,$4 FROM missing ORDER BY id
 LIMIT greatest(0,$5::bigint-(SELECT count(*) FROM log_claims)) RETURNING sample_id
 ) SELECT (SELECT count(*) FROM missing)-(SELECT count(*) FROM added)`,
			ids, key.Origin, key.Authority, key.Transfer, claimCapacity).Scan(&refused)
	})
	if err == nil && refused > 0 {
		metrics.Add("claim_quota_refused", refused)
		return errClaimQuota
	}
	return err
}

type decisionSource uint8

const (
	untracked decisionSource = iota
	cachedDecision
	onlineDecision
)

type plannedRow struct {
	index  int
	source decisionSource
	reject bool
}
type writePlan struct {
	pending []plannedRow
	key     scope
	online  *int64
}

// logs_access_source exists before the first access snapshot. It excludes
// incomplete transfers. Missing rows and pauses fail closed.
func transferEpoch(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (int64, error) {
	var epoch int64
	err := q.QueryRow(ctx, "SELECT transfer_epoch FROM logs_access_source WHERE NOT paused").Scan(&epoch)
	return epoch, err
}

func (s *Service) planWrites(ctx context.Context, source *pb.Source, host *pb.Host, rows []sample, ids []string, known map[string]receipt) writePlan {
	var plan writePlan
	var reserved claims
	if len(known) < len(ids) && !host.Deleted && host.Hostid > 0 {
		lookup, stop := context.WithTimeout(ctx, queueTimeout)
		key, found, err := s.reservations(lookup, ids)
		stop()
		if err != nil {
			metrics.Add("claim_errors", 1)
		} else {
			plan.key, reserved = key, found
		}
	}
	policy := s.ownership
	if policy != nil && policy.Scope != plan.key {
		policy = nil
	}
	ids = ids[:0]
	var legacy []int
	for i := range rows {
		r := &rows[i]
		if r.result.Status != "" {
			continue
		}
		id := r.entry.SampleID
		if old, ok := known[id]; ok {
			compare(r, old, source, host)
			continue
		}
		if host.Deleted || host.Hostid <= 0 {
			r.result.Status = "rejected"
			r.result.Reason = "unknown_host"
			continue
		}
		d := decide(id, policy, reserved)
		switch d {
		case local, conflict:
			source := cachedDecision
			if id == "" {
				source = untracked
			}
			plan.pending = append(plan.pending, plannedRow{i, source, d == conflict})
		case uncertain:
			metrics.Add("activation_blocked", 1)
			r.result.Status = "retry"
			r.result.Reason = "ownership_unavailable"
		case claimLegacy:
			ids = append(ids, id)
			legacy = append(legacy, i)
		}
	}
	if len(legacy) > 0 {
		result, epoch := s.resolveLegacy(ctx, ids, plan.key)
		plan.online = epoch
		for _, i := range legacy {
			r := &rows[i].result
			state := result[r.SampleID]
			if state == unresolved {
				r.Status = "retry"
				r.Reason = "control_unavailable"
				continue
			}
			plan.pending = append(plan.pending, plannedRow{i, onlineDecision, state == metricOwner})
		}
	}
	return plan
}

// Proxy grants two seconds for WriteProxy. Leave time for enqueue and commit.
func claimDeadlines(now, deadline time.Time) (time.Time, time.Time) {
	remaining := deadline.Sub(now)
	enqueueBy := deadline.Add(-min(claimTimeout, remaining/3))
	return enqueueBy.Add(-min(queueTimeout, remaining/6)), enqueueBy
}

func (s *Service) resolveLegacy(ctx context.Context, ids []string, key scope) (claims, *int64) {
	deadline, _ := ctx.Deadline()
	claimBy, enqueueBy := claimDeadlines(time.Now(), deadline)
	remote, stop := context.WithDeadline(ctx, claimBy)
	defer stop()
	epoch, err := transferEpoch(remote, s.DB)
	if err != nil {
		metrics.Add("claim_errors", 1)
		return nil, nil
	}
	if !s.deferClaims {
		result, err := s.claim(remote, ids)
		if err == nil {
			return result, &epoch
		}
		metrics.Add("control_errors", 1)
	}
	if epoch == key.Transfer && key.Origin != "" {
		queue, cancel := context.WithDeadline(ctx, enqueueBy)
		defer cancel()
		if err := s.enqueue(queue, ids, key); err != nil && !errors.Is(err, errClaimQuota) {
			metrics.Add("claim_errors", 1)
		}
	}
	return nil, nil
}
