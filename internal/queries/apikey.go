package queries

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

func (s *Store) GetAPIKeyByHash(ctx context.Context, keyHash string) (*models.APIKey, error) {
	var k models.APIKey
	err := s.Pool.QueryRow(ctx, `
		select api_key_id::text, user_id::text, name, key_hash, key_prefix, last_used_at, created_at
		from api_key where key_hash = $1`, keyHash).
		Scan(&k.ID, &k.UserID, &k.Name, &k.KeyHash, &k.KeyPrefix, &k.LastUsedAt, &k.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Store) TouchAPIKeyLastUsed(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `update api_key set last_used_at = now() where api_key_id = $1`, id)
	return err
}

type CreateAPIKeyInput struct {
	ID        string
	UserID    string
	Name      string
	KeyHash   string
	KeyPrefix string
}

func (s *Store) CreateAPIKey(ctx context.Context, in CreateAPIKeyInput) (*models.APIKey, error) {
	var k models.APIKey
	err := s.Pool.QueryRow(ctx, `
		insert into api_key (api_key_id, user_id, name, key_hash, key_prefix, created_at)
		values ($1, $2, $3, $4, $5, now())
		returning api_key_id::text, user_id::text, name, key_hash, key_prefix, last_used_at, created_at`,
		in.ID, in.UserID, in.Name, in.KeyHash, in.KeyPrefix).
		Scan(&k.ID, &k.UserID, &k.Name, &k.KeyHash, &k.KeyPrefix, &k.LastUsedAt, &k.CreatedAt)
	return &k, err
}

func (s *Store) ListAPIKeys(ctx context.Context, userID string) ([]models.APIKey, error) {
	rows, err := s.Pool.Query(ctx, `
		select api_key_id::text, user_id::text, name, key_hash, key_prefix, last_used_at, created_at
		from api_key where user_id = $1 order by created_at desc`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.APIKey{}
	for rows.Next() {
		var k models.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyHash, &k.KeyPrefix, &k.LastUsedAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		k.KeyHash = ""
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAPIKey(ctx context.Context, id, userID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `delete from api_key where api_key_id = $1 and user_id = $2`, id, userID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
