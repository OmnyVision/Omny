package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// WorkerLease — лизинг worker'а (fencing token + срок действия).
type WorkerLease struct {
	WorkerID      string `json:"worker_id"`
	FencingToken  string `json:"fencing_token"`
	ExpiresAt     int64  `json:"expires_at"`
	LastHeartbeat int64  `json:"last_heartbeat"`
}

// AcquireWorkerLease пытается захватить лизинг для workerID.
// Возвращает fencing token и признак успеха. Если лизинг удерживается другим
// worker'ом и не истёк — возвращает acquired=false.
func (p *Postgres) AcquireWorkerLease(ctx context.Context, workerID string, ttlSeconds int64) (string, bool, error) {
	start := time.Now()
	defer p.observeQuery(start)

	token := newFencingToken()
	now := time.Now().Unix()
	expires := now + ttlSeconds

	var got string
	err := p.pool.QueryRow(ctx, `
		INSERT INTO worker_leases (worker_id, fencing_token, expires_at, last_heartbeat)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (worker_id) DO UPDATE
			SET fencing_token = EXCLUDED.fencing_token,
			    expires_at = EXCLUDED.expires_at,
			    last_heartbeat = EXCLUDED.last_heartbeat
			WHERE worker_leases.fencing_token = EXCLUDED.fencing_token
			   OR worker_leases.expires_at < $4
		RETURNING fencing_token`,
		workerID, token, expires, now).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return got, got == token, nil
}

// RenewWorkerLease продлевает лизинг, если fencing token совпадает.
// Возвращает false, если лизинг был перехвачен другим worker'ом.
func (p *Postgres) RenewWorkerLease(ctx context.Context, workerID, token string, ttlSeconds int64) (bool, error) {
	start := time.Now()
	defer p.observeQuery(start)

	now := time.Now().Unix()
	expires := now + ttlSeconds
	tag, err := p.pool.Exec(ctx, `
		UPDATE worker_leases SET expires_at = $1, last_heartbeat = $2
		WHERE worker_id = $3 AND fencing_token = $4`,
		expires, now, workerID, token)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ListWorkerLeases возвращает активные (не истёкшие) лизинги worker'ов.
func (p *Postgres) ListWorkerLeases(ctx context.Context) ([]WorkerLease, error) {
	start := time.Now()
	defer p.observeQuery(start)

	now := time.Now().Unix()
	rows, err := p.pool.Query(ctx, `
		SELECT worker_id, fencing_token, expires_at, last_heartbeat
		FROM worker_leases WHERE expires_at > $1 ORDER BY worker_id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []WorkerLease
	for rows.Next() {
		var l WorkerLease
		if err := rows.Scan(&l.WorkerID, &l.FencingToken, &l.ExpiresAt, &l.LastHeartbeat); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListActiveWorkerIDs возвращает отсортированные ID активных (не истёкших) worker'ов.
// Используется для динамического шардирования (rebalancing при failover).
func (p *Postgres) ListActiveWorkerIDs(ctx context.Context) ([]string, error) {
	start := time.Now()
	defer p.observeQuery(start)

	now := time.Now().Unix()
	rows, err := p.pool.Query(ctx, `
		SELECT worker_id FROM worker_leases WHERE expires_at > $1 ORDER BY worker_id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// newFencingToken генерирует случайный fencing token.
func newFencingToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().String()))
	}
	return hex.EncodeToString(b)
}
