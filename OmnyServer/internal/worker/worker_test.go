package worker

import (
	"context"
	"sort"
	"testing"
)

// memLeaseStore — in-memory реализация LeaseStore для тестов.
type memLeaseStore struct {
	active map[string]bool
}

func (s *memLeaseStore) AcquireWorkerLease(_ context.Context, workerID string, _ int64) (string, bool, error) {
	s.active[workerID] = true
	return "token-" + workerID, true, nil
}

func (s *memLeaseStore) RenewWorkerLease(_ context.Context, workerID, _ string, _ int64) (bool, error) {
	return s.active[workerID], nil
}

func (s *memLeaseStore) ListActiveWorkerIDs(_ context.Context) ([]string, error) {
	var ids []string
	for id := range s.active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func TestManagerDynamicRebalancing(t *testing.T) {
	store := &memLeaseStore{active: map[string]bool{}}

	// Три worker'а.
	m0 := NewManager(store, "worker-0", 30)
	m1 := NewManager(store, "worker-1", 30)
	m2 := NewManager(store, "worker-2", 30)
	if !m0.Acquire(context.Background()) || !m1.Acquire(context.Background()) || !m2.Acquire(context.Background()) {
		t.Fatal("не удалось захватить лизинги")
	}

	// Каждый host принадлежит ровно одному worker'у.
	for hostID := uint64(1); hostID <= 100; hostID++ {
		owners := 0
		for _, m := range []*Manager{m0, m1, m2} {
			snapshot, err := m.Snapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.OwnsHost(hostID) {
				owners++
			}
		}
		if owners != 1 {
			t.Fatalf("host %d владеет %d worker'ов, want 1", hostID, owners)
		}
	}

	// Failover: worker-0 упал (лизинг истёк) — оставшиеся перераспределяют его хосты.
	delete(store.active, "worker-0")
	for hostID := uint64(1); hostID <= 100; hostID++ {
		owners := 0
		for _, m := range []*Manager{m1, m2} {
			snapshot, err := m.Snapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.OwnsHost(hostID) {
				owners++
			}
		}
		if owners != 1 {
			t.Fatalf("после failover host %d владеет %d worker'ов, want 1", hostID, owners)
		}
	}

	// Упавший worker-0 больше не владеет ничем.
	if _, err := m0.Snapshot(context.Background()); err == nil {
		t.Fatal("missing worker in snapshot")
	}
}

func TestHashHostIDDeterministic(t *testing.T) {
	a := HashHostID(12345)
	b := HashHostID(12345)
	if a != b {
		t.Fatalf("hash не детерминирован: %d != %d", a, b)
	}
}
