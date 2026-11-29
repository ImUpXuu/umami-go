package queries

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const pixelColumns = `pixel_id::text, name, slug, user_id::text, team_id::text, created_at, updated_at, deleted_at`

func scanPixel(row pgx.Row) (*models.Pixel, error) {
	var p models.Pixel
	if err := row.Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt, &p.DeletedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetPixel(ctx context.Context, id string) (*models.Pixel, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanPixel(s.Pool.QueryRow(ctx, `select `+pixelColumns+` from pixel where pixel_id = $1`, id))
}

var PixelSortFields = []string{"name", "slug", "createdAt"}

var pixelColumnForSort = map[string]string{"name": "name", "slug": "slug", "createdAt": "created_at"}

// GetUserPixels mirrors getUserPixels(): own pixels with NO deleted_at filter.
func (s *Store) GetUserPixels(ctx context.Context, userID string, opt ListOptions) (models.Page[models.Pixel], error) {
	where := "user_id = $1"
	args := []any{userID}
	if opt.Search != "" {
		v := "%" + escapeLike(opt.Search) + "%"
		args = append(args, v)
		where += fmt.Sprintf(" and (name ilike $%d or slug ilike $%d)", len(args), len(args))
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from pixel where `+where, args...).Scan(&count); err != nil {
		return models.Page[models.Pixel]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	order := "order by created_at desc"
	if opt.OrderBy != "" && isWhitelisted(PixelSortFields, opt.OrderBy) {
		order = fmt.Sprintf("order by %s %s", pixelColumnForSort[opt.OrderBy], opt.Direction())
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`select %s from pixel where %s %s limit $%d offset $%d`,
		pixelColumns, where, order, limitArg, offsetArg), append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[models.Pixel]{}, err
	}
	defer rows.Close()
	data := []models.Pixel{}
	for rows.Next() {
		var p models.Pixel
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt, &p.DeletedAt); err != nil {
			return models.Page[models.Pixel]{}, err
		}
		data = append(data, p)
	}
	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	if opt.Search != "" {
		page.Search = opt.Search
	}
	if opt.OrderBy != "" && isWhitelisted(PixelSortFields, opt.OrderBy) {
		page.OrderBy = opt.OrderBy
	}
	return page, rows.Err()
}

func (s *Store) CreatePixel(ctx context.Context, p models.Pixel) (*models.Pixel, error) {
	out, err := scanPixel(s.Pool.QueryRow(ctx, `
		insert into pixel (pixel_id, name, slug, user_id, team_id, created_at, updated_at)
		values ($1, $2, $3, $4, $5, now(), now())
		returning `+pixelColumns, p.ID, p.Name, p.Slug, p.UserID, p.TeamID))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return out, err
}

func (s *Store) UpdatePixel(ctx context.Context, id string, name, slug *string) (*models.Pixel, error) {
	out, err := scanPixel(s.Pool.QueryRow(ctx, `
		update pixel set name = coalesce($2, name), slug = coalesce($3, slug), updated_at = now()
		where pixel_id = $1
		returning `+pixelColumns, id, name, slug))
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return out, err
}

func (s *Store) DeletePixel(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `delete from pixel where pixel_id = $1`, id)
	return err
}

// FindPixelBySlug mirrors findPixel({where:{slug, deletedAt:null}}) as used by
// the /p/{slug} pixel endpoint.
func (s *Store) FindPixelBySlug(ctx context.Context, slug string) (*models.Pixel, error) {
	var p models.Pixel
	err := s.Pool.QueryRow(ctx, `
		select pixel_id::text, name, slug, user_id::text, team_id::text,
			created_at, updated_at, deleted_at
		from pixel where slug = $1 and deleted_at is null`, slug,
	).Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt, &p.DeletedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}
