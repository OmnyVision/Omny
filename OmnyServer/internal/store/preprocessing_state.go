package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"omny.dev/server/internal/model"
)

// GetPreprocessingState возвращает персистентное состояние stateful-шага.
// Если состояния ещё нет, возвращается нулевое состояние без ошибки (первый опрос).
func (p *Postgres) GetPreprocessingState(ctx context.Context, itemID uint64, key string) (model.PreprocessingState, error) {
	start := time.Now()
	defer p.observeQuery(start)

	return readPreprocessingState(ctx, p.pool, itemID, key)
}

type stateQueries interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func readPreprocessingState(ctx context.Context, q stateQueries, itemID uint64, key string) (model.PreprocessingState, error) {
	var s model.PreprocessingState
	var lastValue *string
	var lastTimestamp *int64
	err := q.QueryRow(ctx,
		`SELECT last_value, last_timestamp FROM preprocessing_state WHERE item_id = $1 AND state_key = $2`,
		itemID, key,
	).Scan(&lastValue, &lastTimestamp)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.PreprocessingState{}, nil
	}
	if err != nil {
		return s, err
	}
	if lastValue != nil {
		s.LastValue = *lastValue
	}
	if lastTimestamp != nil {
		s.HasTimestamp = true
		s.LastTimestamp = *lastTimestamp
	}
	return s, nil
}

// SetPreprocessingState атомарно сохраняет состояние stateful-шага (upsert).
// version инкрементируется для отслеживания конкурентных обновлений.
func (p *Postgres) SetPreprocessingState(ctx context.Context, itemID uint64, key string, s model.PreprocessingState) error {
	start := time.Now()
	defer p.observeQuery(start)

	return writePreprocessingState(ctx, p.pool, itemID, key, s)
}
func writePreprocessingState(ctx context.Context, q stateQueries, itemID uint64, key string, s model.PreprocessingState) error {
	_, err := q.Exec(ctx, `
		INSERT INTO preprocessing_state (item_id, state_key, last_value, last_timestamp, version)
		VALUES ($1, $2, $3, $4, 1)
		ON CONFLICT (item_id, state_key) DO UPDATE
			SET last_value = EXCLUDED.last_value,
			    last_timestamp = EXCLUDED.last_timestamp,
			    version = preprocessing_state.version + 1`,
		itemID, key, s.LastValue, s.LastTimestamp,
	)
	return err
}
