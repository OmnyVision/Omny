// Package worker управляет лизингом worker'а и шардированием опроса.
package worker

import (
	"context"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"
)

// LeaseStore — минимальный контракт хранилища лизингов.
type LeaseStore interface {
	AcquireWorkerLease(ctx context.Context, workerID string, ttlSeconds int64) (string, bool, error)
	RenewWorkerLease(ctx context.Context, workerID, token string, ttlSeconds int64) (bool, error)
	// IDs are unique and sorted by worker_id.
	ListActiveWorkerIDs(ctx context.Context) ([]string, error)
}

// Lease — активный лизинг worker'а.
type Lease struct {
	workerID string
	token    string
	ttl      int64
	store    LeaseStore
}

// AcquireLease захватывает лизинг для workerID. Возвращает (nil, false) при конфликте.
func AcquireLease(ctx context.Context, store LeaseStore, workerID string, ttl time.Duration) (*Lease, bool, error) {
	ttlSec := int64(ttl.Seconds())
	if ttlSec <= 0 {
		ttlSec = 30
	}
	token, ok, err := store.AcquireWorkerLease(ctx, workerID, ttlSec)
	if err != nil || !ok {
		return nil, ok, err
	}
	return &Lease{workerID: workerID, token: token, ttl: ttlSec, store: store}, true, nil
}

// Renew продлевает лизинг. Возвращает false, если лизинг потерян.
func (l *Lease) Renew(ctx context.Context) bool {
	if l == nil {
		return true
	}
	ok, err := l.store.RenewWorkerLease(ctx, l.workerID, l.token, l.ttl)
	return err == nil && ok
}

// Manager управляет лизингом и динамическим шардированием опроса.
// Шарды пересчитываются по списку активных worker'ов: при failover упавшего
// worker'а его хосты перераспределяются между оставшимися (rebalancing).
type Manager struct {
	store    LeaseStore
	workerID string
	ttl      int64
	lease    *Lease
}

// NewManager создаёт менеджер лизинга/шардирования.
func NewManager(store LeaseStore, workerID string, ttl time.Duration) *Manager {
	ttlSec := int64(ttl.Seconds())
	if ttlSec <= 0 {
		ttlSec = 30
	}
	return &Manager{store: store, workerID: workerID, ttl: ttlSec}
}

// Acquire захватывает лизинг. Возвращает false при конфликте (другой worker владеет ID).
func (m *Manager) Acquire(ctx context.Context) bool {
	lease, ok, err := AcquireLease(ctx, m.store, m.workerID, time.Duration(m.ttl)*time.Second)
	if err != nil || !ok {
		return false
	}
	m.lease = lease
	return true
}

// Active продлевает лизинг и сообщает, удерживает ли worker его.
func (m *Manager) Active(ctx context.Context) bool {
	if m.lease == nil && !m.Acquire(ctx) {
		return false
	}
	if !m.lease.Renew(ctx) {
		m.lease = nil
		return false
	}
	return true
}

// Snapshot describes the ownership distribution for one poll pass.
type Snapshot struct{ position, count uint64 }

func (m *Manager) Snapshot(ctx context.Context) (*Snapshot, error) {
	ids, err := m.store.ListActiveWorkerIDs(ctx)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		if id == m.workerID {
			return &Snapshot{uint64(i), uint64(len(ids))}, nil
		}
	}
	return nil, fmt.Errorf("worker %q missing from %d active leases", m.workerID, len(ids))
}

func (s *Snapshot) OwnsHost(host uint64) bool { return HashHostID(host)%s.count == s.position }

// Pass bounds work by the earliest expiry the renewal can have written (epoch seconds).
func (m *Manager) Pass(ctx context.Context) (context.Context, context.CancelFunc, bool) {
	deadline := time.Now().Truncate(time.Second).Add(time.Duration(m.ttl) * time.Second)
	pass, cancel := context.WithDeadline(ctx, deadline)
	if !m.Active(pass) {
		cancel()
		return ctx, nil, false
	}
	lease := m.lease
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(time.Duration(m.ttl) * time.Second / 3)
		defer ticker.Stop()
		for {
			select {
			case <-pass.Done():
				return
			case <-ticker.C:
				if !lease.Renew(pass) {
					cancel()
					return
				}
			}
		}
	}()
	return pass, func() { cancel(); <-stopped }, true
}

// HashHostID — детерминированный хеш host_id (FNV-1a).
func HashHostID(hostID uint64) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.FormatUint(hostID, 10)))
	return h.Sum64()
}
