package queries

import (
	"context"
	"fmt"

	"github.com/umami-go/umami/internal/models"
)

// GetTeamWebsites mirrors getTeamWebsites(): team websites with createUser attached.
func (s *Store) GetTeamWebsites(ctx context.Context, teamID string, opt ListOptions) (models.Page[models.WebsiteWithShare], error) {
	where := "w.team_id = $1 and w.deleted_at is null"
	// The reference passes no filter defaults here, so Prisma returns rows in insertion
	// order; created_at asc is the closest deterministic match.
	return s.listWebsitesJoin(ctx, where, []any{teamID}, opt, "created_at asc", false, "created_at asc")
}

// GetTeamLinks mirrors getTeamLinks(): note the reference does NOT filter
// deleted_at here, and returns the page with `createUser`-less rows.
func (s *Store) GetTeamLinks(ctx context.Context, teamID string, opt ListOptions) (models.Page[map[string]any], error) {
	return s.listTeamEntities(ctx, "link", "link_id", "team_id", teamID, opt)
}

func (s *Store) GetTeamPixels(ctx context.Context, teamID string, opt ListOptions) (models.Page[map[string]any], error) {
	return s.listTeamEntities(ctx, "pixel", "pixel_id", "team_id", teamID, opt)
}

func (s *Store) listTeamEntities(ctx context.Context, table, idCol, scopeCol, scopeID string, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	args := []any{scopeID}
	if opt.Search != "" {
		search = " and name ilike $2"
		args = append(args, "%"+escapeLike(opt.Search)+"%")
	}
	var count int64
	if err := s.Pool.QueryRow(ctx,
		fmt.Sprintf(`select count(*) from %s where %s = $1%s`, table, scopeCol, search), args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	cols := idCol + `::text, name, slug, user_id::text, team_id::text, created_at, updated_at, deleted_at`
	if table == "link" {
		cols = idCol + `::text, name, url, slug, user_id::text, team_id::text, created_at, updated_at, deleted_at`
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(
		`select %s from %s where %s = $1%s order by created_at desc limit $%d offset $%d`,
		cols, table, scopeCol, search, limitArg, offsetArg), append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		row := map[string]any{}
		var (
			id, name, slug                  string
			url                             string
			userID, teamID                  *string
			createdAt, updatedAt, deletedAt *models.Time
		)
		if table == "link" {
			if err := rows.Scan(&id, &name, &url, &slug, &userID, &teamID, &createdAt, &updatedAt, &deletedAt); err != nil {
				return models.Page[map[string]any]{}, err
			}
			row["url"] = url
		} else {
			if err := rows.Scan(&id, &name, &slug, &userID, &teamID, &createdAt, &updatedAt, &deletedAt); err != nil {
				return models.Page[map[string]any]{}, err
			}
		}
		row["id"] = id
		row["name"] = name
		row["slug"] = slug
		row["userId"] = userID
		row["teamId"] = teamID
		row["createdAt"] = createdAt
		row["updatedAt"] = updatedAt
		row["deletedAt"] = deletedAt
		data = append(data, row)
	}
	return models.NewPage(data, count, opt.PageNumber(), opt.Size()), rows.Err()
}

// GetTeamBoards mirrors getTeamBoards(): type != 'dashboard'.
func (s *Store) GetTeamBoards(ctx context.Context, teamID string, opt ListOptions) (models.Page[models.Board], error) {
	rows, err := s.Pool.Query(ctx, `
		select board_id::text, type, name, description, parameters, user_id::text, team_id::text, created_at, updated_at
		from board where team_id = $1 and type <> 'dashboard'
		order by created_at desc limit $2 offset $3`, teamID, opt.Size(), opt.Offset())
	if err != nil {
		return models.Page[models.Board]{}, err
	}
	defer rows.Close()
	data := []models.Board{}
	for rows.Next() {
		var b models.Board
		var params []byte
		if err := rows.Scan(&b.ID, &b.Type, &b.Name, &b.Description, &params, &b.UserID, &b.TeamID, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return models.Page[models.Board]{}, err
		}
		b.Parameters = params
		data = append(data, b)
	}
	if err := rows.Err(); err != nil {
		return models.Page[models.Board]{}, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from board where team_id = $1 and type <> 'dashboard'`, teamID).Scan(&count); err != nil {
		return models.Page[models.Board]{}, err
	}
	return models.NewPage(data, count, opt.PageNumber(), opt.Size()), nil
}
