package queries

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const linkColumns = `link_id::text, name, url, slug, user_id::text, team_id::text, created_at, updated_at, deleted_at`

func scanLink(row pgx.Row) (*models.Link, error) {
	var l models.Link
	if err := row.Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt, &l.DeletedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &l, nil
}

func (s *Store) GetLink(ctx context.Context, id string) (*models.Link, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanLink(s.Pool.QueryRow(ctx, `select `+linkColumns+` from link where link_id = $1`, id))
}

var LinkSortFields = []string{"name", "slug", "url", "createdAt"}

var linkColumnForSort = map[string]string{
	"name": "name", "slug": "slug", "url": "url", "createdAt": "created_at",
}

// GetUserLinks mirrors getUserLinks(): own, non-deleted, search on name/url/slug.
func (s *Store) GetUserLinks(ctx context.Context, userID string, opt ListOptions) (models.Page[models.Link], error) {
	where := "user_id = $1 and deleted_at is null"
	args := []any{userID}
	if opt.Search != "" {
		v := "%" + escapeLike(opt.Search) + "%"
		args = append(args, v)
		where += fmt.Sprintf(" and (name ilike $%d or url ilike $%d or slug ilike $%d)", len(args), len(args), len(args))
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from link where `+where, args...).Scan(&count); err != nil {
		return models.Page[models.Link]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	order := "order by created_at desc"
	if opt.OrderBy != "" && isWhitelisted(LinkSortFields, opt.OrderBy) {
		order = fmt.Sprintf("order by %s %s", linkColumnForSort[opt.OrderBy], opt.Direction())
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`select %s from link where %s %s limit $%d offset $%d`,
		linkColumns, where, order, limitArg, offsetArg), append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[models.Link]{}, err
	}
	defer rows.Close()
	data := []models.Link{}
	for rows.Next() {
		var l models.Link
		if err := rows.Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt, &l.DeletedAt); err != nil {
			return models.Page[models.Link]{}, err
		}
		data = append(data, l)
	}
	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	if opt.OrderBy != "" && isWhitelisted(LinkSortFields, opt.OrderBy) {
		page.OrderBy = opt.OrderBy
	}
	if opt.Search != "" {
		page.Search = opt.Search
	}
	return page, rows.Err()
}

func (s *Store) CreateLink(ctx context.Context, l models.Link) (*models.Link, error) {
	out, err := scanLink(s.Pool.QueryRow(ctx, `
		insert into link (link_id, name, url, slug, user_id, team_id, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, now(), now())
		returning `+linkColumns, l.ID, l.Name, l.URL, l.Slug, l.UserID, l.TeamID))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return out, err
}

func (s *Store) UpdateLink(ctx context.Context, id string, name, url, slug *string) (*models.Link, error) {
	out, err := scanLink(s.Pool.QueryRow(ctx, `
		update link set name = coalesce($2, name), url = coalesce($3, url), slug = coalesce($4, slug), updated_at = now()
		where link_id = $1
		returning `+linkColumns, id, name, url, slug))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return out, err
}

func (s *Store) DeleteLink(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `delete from link where link_id = $1`, id)
	return err
}

// FindLinkBySlug mirrors findLink({where:{slug, deletedAt:null}}) as used by the
// /q/{slug} redirect endpoint.
func (s *Store) FindLinkBySlug(ctx context.Context, slug string) (*models.Link, error) {
	return scanLink(s.Pool.QueryRow(ctx, `
		select `+linkColumns+` from link
		where slug = $1 and deleted_at is null`, slug))
}
