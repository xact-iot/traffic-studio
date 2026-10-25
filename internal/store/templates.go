package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"traffic-studio/internal/ids"
	"traffic-studio/internal/model"
)

// SaveIncidentTemplate creates or updates a template; expectRevision > 0
// guards against lost updates.
func (s *Store) SaveIncidentTemplate(ctx context.Context, t *model.IncidentTemplate, expectRevision int64) error {
	return s.Tx(ctx, func(tx *sql.Tx) error { return s.SaveIncidentTemplateTx(ctx, tx, t, expectRevision) })
}

// SaveIncidentTemplateTx is SaveIncidentTemplate within a transaction.
func (s *Store) SaveIncidentTemplateTx(ctx context.Context, tx *sql.Tx, t *model.IncidentTemplate, expectRevision int64) error {
	if t.ID == "" {
		t.ID = ids.New()
	}
	var cur int64
	err := tx.QueryRowContext(ctx, s.q(`SELECT revision FROM incident_templates WHERE tenant=? AND scope=? AND id=?`), t.Tenant, t.Scope, t.ID).Scan(&cur)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if expectRevision > 0 && cur != expectRevision {
		return ErrConflict
	}
	t.Revision = cur + 1
	t.UpdatedAt = time.Now().UTC()
	data, err := encode(t)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, s.q(`INSERT INTO incident_templates(tenant, scope, id, revision, data, updated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(tenant, scope, id) DO UPDATE SET revision=excluded.revision, data=excluded.data, updated_at=excluded.updated_at`),
		t.Tenant, t.Scope, t.ID, t.Revision, data, t.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

// GetIncidentTemplate returns a stored template.
func (s *Store) GetIncidentTemplate(ctx context.Context, tenant, scope, id string) (*model.IncidentTemplate, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM incident_templates WHERE tenant=? AND scope=? AND id=?`), tenant, scope, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var t model.IncidentTemplate
	if err := json.Unmarshal([]byte(data), &t); err != nil {
		return nil, err
	}
	t.Tenant, t.Scope = tenant, scope
	return &t, nil
}

// ListIncidentTemplates returns the stored templates (not the built-ins).
func (s *Store) ListIncidentTemplates(ctx context.Context, tenant, scope string) ([]model.IncidentTemplate, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM incident_templates WHERE tenant=? AND scope=? ORDER BY id`), tenant, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.IncidentTemplate{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var t model.IncidentTemplate
		if err := json.Unmarshal([]byte(data), &t); err != nil {
			return nil, err
		}
		t.Tenant, t.Scope = tenant, scope
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteIncidentTemplate removes a template.
func (s *Store) DeleteIncidentTemplate(ctx context.Context, tenant, scope, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM incident_templates WHERE tenant=? AND scope=? AND id=?`), tenant, scope, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
