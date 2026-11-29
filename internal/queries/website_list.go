package queries

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

// ListOptions is the validated paging/sorting/search subset of QueryFilters used
// by list endpoints (src/lib/sort.ts + prisma.pagedQuery).
type ListOptions struct {
	Page           int
	PageSize       int
	OrderBy        string
	SortDescending bool
	Search         string
}

// PageNumber mirrors prisma.pagedQuery's `page || 1`.
func (o ListOptions) PageNumber() int {
	if o.Page <= 0 {
		return 1
	}
	return o.Page
}

func (o ListOptions) Size() int {
	if o.PageSize <= 0 {
		return 20
	}
	return o.PageSize
}

func (o ListOptions) Offset() int { return o.Size() * (o.PageNumber() - 1) }

func (o ListOptions) Direction() string {
	if o.SortDescending {
		return "desc"
	}
	return "asc"
}

// WebsiteSortFields mirrors WEBSITE_SORT_FIELDS in src/queries/prisma/website.ts.
var WebsiteSortFields = []string{"name", "domain", "createdAt"}

var websiteColumnForSort = map[string]string{
	"name": "name", "domain": "domain", "createdAt": "created_at",
}

// orderClause builds `order by <col> <dir>` for a whitelisted field, otherwise the
// caller-provided default.
func orderClause(allowed []string, columns map[string]string, field, dir, fallback string) string {
	for _, a := range allowed {
		if a == field {
			if col, ok := columns[field]; ok {
				return fmt.Sprintf("order by %s %s", col, dir)
			}
		}
	}
	return "order by " + fallback
}

// searchClause builds an OR of ILIKE clauses over the given columns, mirroring
// prisma.getSearchParameters (case-insensitive contains, no wildcard escaping in
// the reference's Prisma `contains`).
func searchClause(search string, startArg int, columns ...string) (string, []any) {
	if search == "" {
		return "", nil
	}
	parts := make([]string, 0, len(columns))
	for i := range columns {
		parts = append(parts, fmt.Sprintf("%s ilike $%d", columns[i], startArg+i))
	}
	args := make([]any, len(columns))
	for i := range args {
		args[i] = "%" + escapeLike(search) + "%"
	}
	return " and (" + strings.Join(parts, " or ") + ")", args
}

// GetUserWebsites mirrors getUserWebsites(): own websites, with the owner attached
// as `user`, default order by name asc.
func (s *Store) GetUserWebsites(ctx context.Context, userID string, opt ListOptions) (models.Page[models.WebsiteWithShare], error) {
	where := "w.user_id = $1 and w.deleted_at is null"
	args := []any{userID}
	return s.listWebsites(ctx, where, args, opt, "name asc", true)
}

// GetAllUserWebsitesIncludingTeamAccess mirrors getAllUserWebsitesIncludingTeamAccess().
func (s *Store) GetAllUserWebsitesIncludingTeamAccess(ctx context.Context, userID string, opt ListOptions) (models.Page[models.WebsiteWithShare], error) {
	where := `w.deleted_at is null and (
		w.user_id = $1
		or (w.team_id is not null and exists (
			select 1 from team t join team_user tu on tu.team_id = t.team_id
			where t.team_id = w.team_id and t.deleted_at is null and tu.user_id = $1
		))
	)`
	args := []any{userID}
	return s.listWebsites(ctx, where, args, opt, "name asc", true)
}

func (s *Store) listWebsites(ctx context.Context, where string, args []any, opt ListOptions, fallbackOrder string, withOwner bool) (models.Page[models.WebsiteWithShare], error) {
	return s.listWebsitesJoin(ctx, where, args, opt, fallbackOrder, withOwner, "name asc")
}

// listWebsitesJoin is the shared implementation; explicitOrder is used when the
// caller passes no direction (team lists default to creation order).
func (s *Store) listWebsitesJoin(ctx context.Context, where string, args []any, opt ListOptions, fallbackOrder string, withOwner bool, explicitOrder string) (models.Page[models.WebsiteWithShare], error) {
	search, searchArgs := searchClause(opt.Search, len(args)+1, "w.name", "w.domain")
	fullWhere := where + search
	args = append(args, searchArgs...)

	order := orderClause(WebsiteSortFields, websiteColumnForSort, opt.OrderBy, opt.Direction(), fallbackOrder)

	// Count first.
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from website w where `+fullWhere, args...).Scan(&count); err != nil {
		return models.Page[models.WebsiteWithShare]{}, err
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	q := fmt.Sprintf(`
		select w.website_id::text, w.name, w.domain, w.reset_at, w.user_id::text, w.team_id::text,
			w.created_by::text, w.created_at, w.updated_at, w.deleted_at, w.recorder_enabled, w.replay_config,
			u.username, u.user_id::text
		from website w
		left join "user" u on u.user_id = w.user_id
		where %s
		%s
		limit $%d offset $%d`, fullWhere, order, limitArg, offsetArg)

	rows, err := s.Pool.Query(ctx, q, append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[models.WebsiteWithShare]{}, err
	}
	defer rows.Close()

	data := []models.WebsiteWithShare{}
	var ids []string
	for rows.Next() {
		var (
			w      models.WebsiteWithShare
			config []byte
		)
		if err := scanListWebsite(rows, &w, &config); err != nil {
			return models.Page[models.WebsiteWithShare]{}, err
		}
		if config != nil {
			w.ReplayConfig = config
		}
		data = append(data, w)
		ids = append(ids, w.ID)
	}
	if err := rows.Err(); err != nil {
		return models.Page[models.WebsiteWithShare]{}, err
	}

	shareIDs, err := s.latestShareSlugs(ctx, ids)
	if err != nil {
		return models.Page[models.WebsiteWithShare]{}, err
	}
	for i := range data {
		if slug, ok := shareIDs[data[i].ID]; ok {
			s := slug
			data[i].ShareID = &s
		}
	}

	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	if opt.OrderBy != "" && isWhitelisted(WebsiteSortFields, opt.OrderBy) {
		page.OrderBy = opt.OrderBy
	} else if fallbackOrder == "name asc" {
		page.OrderBy = "name"
	}
	if opt.Search != "" {
		page.Search = opt.Search
	}
	return page, nil
}

func scanListWebsite(rows pgx.Rows, w *models.WebsiteWithShare, config *[]byte) error {
	var (
		username *string
		ownerID  *string
	)
	if err := rows.Scan(
		&w.ID, &w.Name, &w.Domain, &w.ResetAt, &w.UserID, &w.TeamID,
		&w.CreatedBy, &w.CreatedAt, &w.UpdatedAt, &w.DeletedAt, &w.RecorderEnabled, config,
		&username, &ownerID,
	); err != nil {
		return err
	}
	if username != nil && ownerID != nil {
		w.User = &models.UserRef{ID: *ownerID, Username: *username}
	}
	return nil
}

func isWhitelisted(allowed []string, v string) bool {
	for _, a := range allowed {
		if a == v {
			return true
		}
	}
	return false
}

// latestShareSlugs mirrors attachShareIdToWebsites(): newest share per entity.
func (s *Store) latestShareSlugs(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `
		select distinct on (entity_id) entity_id::text, slug
		from share where entity_id = any($1::uuid[])
		order by entity_id, created_at desc`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, slug string
		if err := rows.Scan(&id, &slug); err != nil {
			return nil, err
		}
		out[id] = slug
	}
	return out, rows.Err()
}
