package queries

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const boardColumns = `board_id::text, type, name, description, parameters, user_id::text, team_id::text, created_at, updated_at`

func scanBoard(row pgx.Row) (*models.Board, error) {
	var (
		b      models.Board
		params []byte
	)
	if err := row.Scan(&b.ID, &b.Type, &b.Name, &b.Description, &params, &b.UserID, &b.TeamID, &b.CreatedAt, &b.UpdatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if params != nil {
		b.Parameters = json.RawMessage(params)
	}
	return &b, nil
}

// GetBoard mirrors getBoard(id).
func (s *Store) GetBoard(ctx context.Context, id string) (*models.Board, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanBoard(s.Pool.QueryRow(ctx, `select `+boardColumns+` from board where board_id = $1`, id))
}

// CreateBoard mirrors createBoard().
func (s *Store) CreateBoard(ctx context.Context, b models.Board) (*models.Board, error) {
	if len(b.Parameters) == 0 {
		b.Parameters = json.RawMessage(`{}`)
	}
	return scanBoard(s.Pool.QueryRow(ctx, `
		insert into board (board_id, type, name, description, parameters, user_id, team_id, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, $7, now(), now())
		returning `+boardColumns, b.ID, b.Type, b.Name, b.Description, []byte(b.Parameters), b.UserID, b.TeamID))
}

// UpdateBoard mirrors updateBoard(): only the mutable fields change; name and
// description default to ” on create, so a partial update keeps them.
func (s *Store) UpdateBoard(ctx context.Context, id string, name, description *string, params []byte) (*models.Board, error) {
	return scanBoard(s.Pool.QueryRow(ctx, `
		update board set
			name = coalesce($2, name),
			description = coalesce($3, description),
			parameters = coalesce($4::jsonb, parameters),
			updated_at = now()
		where board_id = $1
		returning `+boardColumns, id, name, description, nullableBytes(params)))
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}
