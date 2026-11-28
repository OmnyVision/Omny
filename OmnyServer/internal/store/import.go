package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// ImportTemplate — данные для импорта одного шаблона.
type ImportTemplate struct {
	Name        string
	Description string
	Items       []ImportItem
	Triggers    []ImportTrigger
	Macros      []ImportMacro
}

// ImportItem — элемент данных для импорта.
type ImportItem struct {
	Name          string
	Key           string
	Type          int
	ValueType     int
	Delay         string
	History       string
	Trends        string
	Units         string
	Preprocessing []model.PreprocessingStep
}

// ImportTrigger — триггер для импорта.
type ImportTrigger struct {
	Description string
	Expression  string
	Priority    int
}

// ImportMacro — макрос для импорта.
type ImportMacro struct {
	Macro string
	Value string
}

// ImportResult — итог импорта шаблона.
type ImportResult struct {
	TemplateID      uint64 `json:"templateid"`
	Created         bool   `json:"created"`
	ItemsCreated    int    `json:"items_created"`
	ItemsSkipped    int    `json:"items_skipped"`
	TriggersCreated int    `json:"triggers_created"`
	TriggersSkipped int    `json:"triggers_skipped"`
	MacrosSet       int    `json:"macros_set"`
}

// ImportTemplate транзакционно импортирует шаблон с элементами, триггерами и макросами.
// Идемпотентно: повторный импорт переиспользует существующие объекты по name/key/description.
func (p *Postgres) ImportTemplate(ctx context.Context, in ImportTemplate) (ImportResult, error) {
	var res ImportResult

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)

	// Найти или создать шаблон по имени.
	var templateID uint64
	err = tx.QueryRow(ctx, `SELECT templateid FROM templates WHERE name = $1`, in.Name).Scan(&templateID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx,
			`INSERT INTO templates (name, description) VALUES ($1, $2) RETURNING templateid`,
			in.Name, in.Description).Scan(&templateID)
		res.Created = true
	}
	if err != nil {
		return res, err
	}
	res.TemplateID = templateID

	// Элементы (идемпотентно по key в рамках шаблона).
	for _, it := range in.Items {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM items WHERE templateid = $1 AND key_ = $2)`,
			templateID, it.Key).Scan(&exists); err != nil {
			return res, err
		}
		if exists {
			res.ItemsSkipped++
			continue
		}
		preprocessing, err := marshalPreprocessing(it.Preprocessing)
		if err != nil {
			return res, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO items (hostid, name, key_, type, value_type, delay, history, trends, units, status, preprocessing, templateid)
			VALUES (NULL, $1, $2, $3, $4, $5, $6, $7, $8, 0, $9, $10)`,
			it.Name, it.Key, it.Type, it.ValueType, it.Delay, it.History, it.Trends, it.Units, preprocessing, templateID); err != nil {
			return res, err
		}
		res.ItemsCreated++
	}

	// Триггеры (идемпотентно по description в рамках шаблона).
	for _, tr := range in.Triggers {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM triggers WHERE templateid = $1 AND description = $2)`,
			templateID, tr.Description).Scan(&exists); err != nil {
			return res, err
		}
		if exists {
			res.TriggersSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO triggers (description, expression, priority, status, templateid)
			VALUES ($1, $2, $3, 0, $4)`,
			tr.Description, tr.Expression, tr.Priority, templateID); err != nil {
			return res, err
		}
		res.TriggersCreated++
	}

	// Макросы (upsert).
	for _, m := range in.Macros {
		if _, err := tx.Exec(ctx, `
			INSERT INTO template_macros (templateid, macro, value) VALUES ($1, $2, $3)
			ON CONFLICT (templateid, macro) DO UPDATE SET value = EXCLUDED.value`,
			templateID, m.Macro, m.Value); err != nil {
			return res, err
		}
		res.MacrosSet++
	}

	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	return res, nil
}

// SaveTemplateImportReport сохраняет отчёт о совместимости импорта шаблона.
func (p *Postgres) SaveTemplateImportReport(ctx context.Context, templateID uint64, report []byte) error {
	start := time.Now()
	defer p.observeQuery(start)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO template_import_reports (templateid, report) VALUES ($1, $2)
		ON CONFLICT (templateid) DO UPDATE SET report = EXCLUDED.report, created_at = now()`,
		templateID, report)
	return err
}

// GetTemplateImportReport возвращает сохранённый отчёт о совместимости шаблона.
func (p *Postgres) GetTemplateImportReport(ctx context.Context, templateID uint64) ([]byte, error) {
	start := time.Now()
	defer p.observeQuery(start)
	var report []byte
	err := p.pool.QueryRow(ctx,
		`SELECT report FROM template_import_reports WHERE templateid = $1`, templateID).Scan(&report)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return report, err
}
