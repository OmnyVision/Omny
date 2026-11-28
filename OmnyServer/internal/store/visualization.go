package store

import (
	"context"
	"encoding/json"

	"omny.dev/server/internal/model"
)

func (p *Postgres) ListDashboards(ctx context.Context) ([]model.Dashboard, error) {
	rows, err := p.pool.Query(ctx, `SELECT dashboardid, name, private, created_at, updated_at FROM dashboards ORDER BY dashboardid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Dashboard
	for rows.Next() {
		var d model.Dashboard
		if err := rows.Scan(&d.DashboardID, &d.Name, &d.Private, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateDashboard(ctx context.Context, d model.Dashboard) (model.Dashboard, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO dashboards (name, private) VALUES ($1, $2)
		RETURNING dashboardid, created_at, updated_at`,
		d.Name, d.Private).Scan(&d.DashboardID, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

func (p *Postgres) ListWidgets(ctx context.Context, dashboardID uint64) ([]model.Widget, error) {
	rows, err := p.pool.Query(ctx, `SELECT widgetid, dashboardid, type, name, config FROM widget WHERE dashboardid = $1 ORDER BY widgetid`, dashboardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Widget
	for rows.Next() {
		var w model.Widget
		var config []byte
		if err := rows.Scan(&w.WidgetID, &w.DashboardID, &w.Type, &w.Name, &config); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(config, &w.Config)
		if w.Config == nil {
			w.Config = map[string]any{}
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateWidget(ctx context.Context, w model.Widget) (model.Widget, error) {
	config, err := json.Marshal(w.Config)
	if err != nil {
		return w, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO widget (dashboardid, type, name, config) VALUES ($1, $2, $3, $4)
		RETURNING widgetid`,
		w.DashboardID, w.Type, w.Name, config).Scan(&w.WidgetID)
	return w, err
}

func (p *Postgres) ListServices(ctx context.Context) ([]model.Service, error) {
	rows, err := p.pool.Query(ctx, `SELECT serviceid, name, parentid, algorithm, sortorder, status FROM services ORDER BY sortorder, serviceid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Service
	for rows.Next() {
		var s model.Service
		if err := rows.Scan(&s.ServiceID, &s.Name, &s.ParentID, &s.Algorithm, &s.SortOrder, &s.Status); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateService(ctx context.Context, s model.Service) (model.Service, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO services (name, parentid, algorithm, sortorder, status) VALUES ($1, $2, $3, $4, $5)
		RETURNING serviceid`,
		s.Name, s.ParentID, s.Algorithm, s.SortOrder, s.Status).Scan(&s.ServiceID)
	return s, err
}
