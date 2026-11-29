package queries

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

// Board query surface, ported from src/queries/prisma/board.ts.

// BoardSortFields mirrors BOARD_SORT_FIELDS.
var BoardSortFields = []string{"name", "description", "type", "createdAt"}

var boardSortColumns = map[string]string{
	"name": "name", "description": "description", "type": "type", "createdAt": "created_at",
}

// GetUserBoards mirrors getUserBoards(): the caller's personal boards, excluding
// the dashboard board, paged and sorted with the whitelisted sort fields.
func (s *Store) GetUserBoards(ctx context.Context, userID string, opt ListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	where := "user_id = " + b.Add(userID) + " and type != 'dashboard'"
	return s.boardsPage(ctx, where, b, opt)
}

func (s *Store) boardsPage(ctx context.Context, where string, b *SQLBuilder, opt ListOptions) (map[string]any, error) {
	if opt.Search != "" {
		arg := b.Add("%" + opt.Search + "%")
		where += " and (name ilike " + arg + " or description ilike " + arg + ")"
	}
	order := "order by created_at desc"
	if opt.OrderBy != "" {
		if column, ok := boardSortColumns[opt.OrderBy]; ok {
			order = "order by " + column + " " + opt.Direction()
		}
	}
	rows, err := s.Pool.Query(ctx, `select `+boardColumns+` from board where `+where+` `+order+
		` limit $`+strconv.Itoa(len(b.Args())+1)+` offset $`+strconv.Itoa(len(b.Args())+2),
		append(b.Args(), opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []*models.Board{}
	for rows.Next() {
		board, err := scanBoard(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, board)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from board where `+where, b.Args()...).
		Scan(&count); err != nil {
		return nil, err
	}
	page := map[string]any{"data": data, "count": count, "page": opt.PageNumber(),
		"pageSize": opt.Size()}
	if opt.OrderBy != "" && boardSortColumns[opt.OrderBy] != "" {
		page["orderBy"] = opt.OrderBy
	}
	if opt.Search != "" {
		page["search"] = opt.Search
	}
	return page, nil
}

// UpdateBoardWithType is the partial update the /boards/{id} route performs: only
// the supplied fields change, and `type` may be rewritten.
func (s *Store) UpdateBoardWithType(ctx context.Context, id string, boardType, name, description *string, params []byte) (*models.Board, error) {
	return scanBoard(s.Pool.QueryRow(ctx, `
		update board set
			type = coalesce($2, type),
			name = coalesce($3, name),
			description = coalesce($4, description),
			parameters = coalesce($5::jsonb, parameters),
			updated_at = now()
		where board_id = $1
		returning `+boardColumns, id, boardType, name, description, nullableBytes(params)))
}

// DeleteBoard mirrors deleteBoard().
func (s *Store) DeleteBoard(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `delete from board where board_id = $1`, id)
	return err
}

// GetBoardParameters returns the parsed parameters object of a board.
func (s *Store) GetBoardParameters(ctx context.Context, id string) (map[string]any, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx, `select parameters from board where board_id = $1`, id).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out, nil
}
