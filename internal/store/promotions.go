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

// SavePromotion creates or updates a promotion record.
func (s *Store) SavePromotion(ctx context.Context, p *model.Promotion) error {
	if p.ID == "" {
		p.ID = ids.New()
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	data, err := encode(p)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO promotions(id, tenant, scope, state, data, created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, data=excluded.data`),
		p.ID, p.Tenant, p.Scope, p.State, data, p.CreatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Store) GetPromotion(ctx context.Context, tenant, scope, id string) (*model.Promotion, error) {
	var data string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM promotions WHERE id=? AND tenant=? AND scope=?`), id, tenant, scope).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var p model.Promotion
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return nil, err
	}
	p.Tenant, p.Scope = tenant, scope
	return &p, nil
}

// ListPromotions returns promotions, newest first.
func (s *Store) ListPromotions(ctx context.Context, tenant, scope string) ([]model.Promotion, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT data FROM promotions WHERE tenant=? AND scope=? ORDER BY created_at DESC`), tenant, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Promotion{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var p model.Promotion
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			return nil, err
		}
		p.Tenant, p.Scope = tenant, scope
		out = append(out, p)
	}
	return out, rows.Err()
}
