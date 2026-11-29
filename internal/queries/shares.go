package queries

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const shareColumns = `share_id::text, entity_id::text, name, share_type, slug, parameters, created_at, updated_at`

func scanShare(row pgx.Row) (*models.Share, error) {
	var (
		sh  models.Share
		par []byte
	)
	if err := row.Scan(&sh.ID, &sh.EntityID, &sh.Name, &sh.ShareType, &sh.Slug, &par, &sh.CreatedAt, &sh.UpdatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if par != nil {
		sh.Parameters = json.RawMessage(par)
	}
	return &sh, nil
}

// GetShare mirrors getShare(): by share id, no soft-delete filter (the table has none).
func (s *Store) GetShare(ctx context.Context, id string) (*models.Share, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanShare(s.Pool.QueryRow(ctx, `select `+shareColumns+` from share where share_id = $1`, id))
}

// GetShareByCode mirrors getShareByCode(): by slug.
func (s *Store) GetShareByCode(ctx context.Context, slug string) (*models.Share, error) {
	return scanShare(s.Pool.QueryRow(ctx, `select `+shareColumns+` from share where slug = $1`, slug))
}

// GetShareByEntityID mirrors getShareByEntityId(): newest first.
func (s *Store) GetShareByEntityID(ctx context.Context, entityID string) (*models.Share, error) {
	if !isUUID(entityID) {
		return nil, nil
	}
	return scanShare(s.Pool.QueryRow(ctx, `
		select `+shareColumns+` from share where entity_id = $1
		order by created_at desc limit 1`, entityID))
}

// CreateShare mirrors createShare().
func (s *Store) CreateShare(ctx context.Context, sh models.Share) (*models.Share, error) {
	params := sh.Parameters
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	_, err := s.Pool.Exec(ctx, `
		insert into share (share_id, entity_id, name, share_type, slug, parameters, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, now(), now())`,
		sh.ID, sh.EntityID, sh.Name, sh.ShareType, sh.Slug, []byte(params))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	if err != nil {
		return nil, err
	}
	return s.GetShare(ctx, sh.ID)
}

// DeleteSharesByEntityID mirrors deleteSharesByEntityId().
func (s *Store) DeleteSharesByEntityID(ctx context.Context, entityID string) error {
	_, err := s.Pool.Exec(ctx, `delete from share where entity_id = $1`, entityID)
	return err
}

// GetSharesByEntityID mirrors getSharesByEntityId(): paged, created_at desc.
func (s *Store) GetSharesByEntityID(ctx context.Context, entityID string, opt ListOptions) (models.Page[models.Share], error) {
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from share where entity_id = $1`, entityID).Scan(&count); err != nil {
		return models.Page[models.Share]{}, err
	}
	rows, err := s.Pool.Query(ctx, `
		select `+shareColumns+` from share where entity_id = $1
		order by created_at desc limit $2 offset $3`, entityID, opt.Size(), opt.Offset())
	if err != nil {
		return models.Page[models.Share]{}, err
	}
	defer rows.Close()
	data := []models.Share{}
	for rows.Next() {
		var (
			sh  models.Share
			par []byte
		)
		if err := rows.Scan(&sh.ID, &sh.EntityID, &sh.Name, &sh.ShareType, &sh.Slug, &par, &sh.CreatedAt, &sh.UpdatedAt); err != nil {
			return models.Page[models.Share]{}, err
		}
		sh.Parameters = par
		data = append(data, sh)
	}
	return models.NewPage(data, count, opt.PageNumber(), opt.Size()), rows.Err()
}

// UpdateShare mirrors updateShare(): name/slug/parameters all replaced.
func (s *Store) UpdateShare(ctx context.Context, id, name, slug string, params []byte) (*models.Share, error) {
	sh, err := scanShare(s.Pool.QueryRow(ctx, `
		update share set name = $2, slug = $3, parameters = $4, updated_at = now()
		where share_id = $1
		returning `+shareColumns, id, name, slug, []byte(params)))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return sh, err
}

func (s *Store) DeleteShare(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `delete from share where share_id = $1`, id)
	return err
}
