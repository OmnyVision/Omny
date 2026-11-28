package history

import (
	"context"
	"errors"
	"time"

	"omny.dev/server/internal/store"
)

// Общая транзакция для небольших запросов с непересекающимися ID.
type writeBatch struct {
	samples  []store.Sample
	ids      map[string]bool
	done     chan struct{}
	outcomes []store.Outcome
	err      error
	timer    *time.Timer
	requests int
}

func (b *writeBatch) fits(samples []store.Sample) bool {
	if len(b.samples)+len(samples) > MaxSamples {
		return false
	}
	for _, s := range samples {
		if s.ID != "" && b.ids[s.ID] {
			return false
		}
	}
	return true
}

// Сбор до 1000 записей или пяти миллисекунд с независимым результатом каждой партии.
func (w *Writer) commit(ctx context.Context, samples []store.Sample) ([]store.Outcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, nil
	}
	select {
	case w.pendingSlots <- struct{}{}:
	default:
		return nil, errors.New("ingest batches busy")
	}
	w.batchMu.Lock()
	b := w.pending
	if b == nil || !b.fits(samples) {
		if b != nil && b.timer.Stop() {
			go w.flush(b)
		}
		b = &writeBatch{ids: make(map[string]bool), done: make(chan struct{})}
		w.transactions.Add(1)
		w.pending = b
		b.timer = time.AfterFunc(5*time.Millisecond, func() { w.flush(b) })
	}
	b.requests++
	offset := len(b.samples)
	b.samples = append(b.samples, samples...)
	for _, s := range samples {
		if s.ID != "" {
			b.ids[s.ID] = true
		}
	}
	if len(b.samples) == MaxSamples {
		w.pending = nil
		if b.timer.Stop() {
			go w.flush(b)
		}
	}
	w.batchMu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.done:
	}
	if b.err != nil {
		return nil, b.err
	}
	return b.outcomes[offset : offset+len(samples)], nil
}

func (w *Writer) flush(b *writeBatch) {
	defer w.transactions.Done()
	w.batchMu.Lock()
	if w.pending == b {
		w.pending = nil
	}
	w.batchMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()
	b.outcomes, b.err = w.st.CommitSamples(ctx, b.samples)
	if b.err == nil && w.metrics != nil {
		for _, r := range b.outcomes {
			w.metrics.RecordIngest(r.Status, r.Duplicate)
		}
	}
	for range b.requests {
		<-w.pendingSlots
	}
	close(b.done)
}
