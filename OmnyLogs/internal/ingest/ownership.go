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

type decision int

const (
	claimLegacy decision = iota
	local
	conflict
	uncertain
)

func decide(id string, p *proof, reserved map[string]bool) decision {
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
	if other, ok := reserved[id]; ok {
		if other {
			return conflict
		}
		return local
	}
	return claimLegacy
}

func (s *Service) claim(ctx context.Context, ids []string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := s.Control.ClaimLogIDs(ctx, &pb.IDs{Ids: ids})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("missing claim response")
	}
	result := make(map[string]bool, len(ids))
	for _, id := range ids {
		result[id] = false
	}
	for _, id := range resp.Ids {
		if seen, ok := result[id]; !ok || seen {
			return nil, errors.New("invalid conflict list")
		}
		result[id] = true
	}
	return result, nil
}

func (s *Service) reservations(ctx context.Context, ids []string) (scope, map[string]bool, error) {
	var key scope
	rs, err := s.DB.Query(ctx, `SELECT s.origin,s.epoch,s.transfer_epoch,coalesce(c.sample_id,''),coalesce(c.conflict,false)
 FROM log_claim_scope s LEFT JOIN log_claims c ON (c.origin,c.epoch,c.transfer_epoch)=(s.origin,s.epoch,s.transfer_epoch)
 AND c.sample_id=ANY($1) AND c.conflict IS NOT NULL AND c.expires>now()`, ids)
	if err != nil {
		return key, nil, err
	}
	defer rs.Close()
	found := map[string]bool{}
	for rs.Next() {
		var id string
		var other bool
		if err := rs.Scan(&key.Origin, &key.Authority, &key.Transfer, &id, &other); err != nil {
			return scope{}, nil, err
		}
		if id != "" {
			found[id] = other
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

func (s *Service) enqueue(ctx context.Context, ids []string, key scope) error {
	if key.Origin == "" {
		return errors.New("no confirmed authority")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Serialize quota checks across replicas, never across an RPC.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(684551016)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO log_claims(sample_id,origin,epoch,transfer_epoch)
 SELECT id,origin,epoch,transfer_epoch FROM unnest($1::text[]) ids(id) CROSS JOIN log_claim_scope
 WHERE (origin,epoch,transfer_epoch)=($2,$3,$4)
 ORDER BY id LIMIT greatest(0,50000-(SELECT count(*) FROM log_claims))
 ON CONFLICT(sample_id) DO UPDATE SET origin=excluded.origin,epoch=excluded.epoch,transfer_epoch=excluded.transfer_epoch,
 conflict=NULL,attempts=0,due=now(),lease=NULL,expires=excluded.expires
 WHERE (log_claims.origin,log_claims.epoch,log_claims.transfer_epoch) IS DISTINCT FROM
 (excluded.origin,excluded.epoch,excluded.transfer_epoch) OR log_claims.expires<=now()`, ids, key.Origin, key.Authority, key.Transfer)
		return err
	})
}
