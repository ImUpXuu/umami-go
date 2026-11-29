package queries

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const teamColumns = `team_id::text, name, access_code, logo_url, two_factor_required, created_at, updated_at, deleted_at`

func scanTeam(row pgx.Row) (*models.Team, error) {
	var t models.Team
	if err := row.Scan(&t.ID, &t.Name, &t.AccessCode, &t.LogoURL, &t.TwoFactorRequired, &t.CreatedAt, &t.UpdatedAt, &t.DeletedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}

// GetTeam mirrors getTeam(): intentionally does NOT filter deleted_at, which is
// what the reference does (the deleted-team quirk documented in the plan).
func (s *Store) GetTeam(ctx context.Context, id string) (*models.Team, error) {
	if !isUUID(id) {
		return nil, nil
	}
	return scanTeam(s.Pool.QueryRow(ctx, `select `+teamColumns+` from team where team_id = $1`, id))
}

// GetTeamMembers mirrors getTeam({includeMembers:true}) — the members array.
func (s *Store) GetTeamMembers(ctx context.Context, teamID string) ([]models.TeamUser, error) {
	rows, err := s.Pool.Query(ctx, `
		select team_user_id::text, team_id::text, user_id::text, role, created_at, updated_at
		from team_user where team_id = $1
		order by created_at asc`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.TeamUser
	for rows.Next() {
		var tu models.TeamUser
		if err := rows.Scan(&tu.ID, &tu.TeamID, &tu.UserID, &tu.Role, &tu.CreatedAt, &tu.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, tu)
	}
	return out, rows.Err()
}

// GetTeamUser mirrors getTeamUser(): membership only counts while the team is not
// soft-deleted.
func (s *Store) GetTeamUser(ctx context.Context, teamID, userID string) (*models.TeamUser, error) {
	if !isUUID(teamID) || !isUUID(userID) {
		return nil, nil
	}
	var tu models.TeamUser
	err := s.Pool.QueryRow(ctx, `
		select tu.team_user_id::text, tu.team_id::text, tu.user_id::text, tu.role, tu.created_at, tu.updated_at
		from team_user tu
		join team t on t.team_id = tu.team_id
		where tu.team_id = $1 and tu.user_id = $2 and t.deleted_at is null`, teamID, userID).
		Scan(&tu.ID, &tu.TeamID, &tu.UserID, &tu.Role, &tu.CreatedAt, &tu.UpdatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &tu, nil
}

// AllUserTeams mirrors getAllUserTeams(): non-deleted teams the user belongs to,
// selected as {id,name,logoUrl} for the login/verify payload.
func (s *Store) AllUserTeams(ctx context.Context, userID string) ([]TeamSummary, error) {
	rows, err := s.Pool.Query(ctx, `
		select t.team_id::text, t.name, t.logo_url
		from team t
		join team_user tu on tu.team_id = t.team_id
		where t.deleted_at is null and tu.user_id = $1
		order by t.created_at asc`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamSummary{}
	for rows.Next() {
		var t TeamSummary
		if err := rows.Scan(&t.ID, &t.Name, &t.LogoURL); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type TeamSummary struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	LogoURL *string `json:"logoUrl"`
}

// GetUserTeams mirrors getUserTeams(): non-deleted teams the user is a member of,
// with members(+user), _count.websites (non-deleted) and _count.members (live
// users). The accessCode is removed unless the caller's team role has team:update.
func (s *Store) GetUserTeams(ctx context.Context, userID string, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	args := []any{userID}
	if opt.Search != "" {
		search = " and t.name ilike $2"
		args = append(args, "%"+escapeLike(opt.Search)+"%")
	}
	order := "order by t.name asc"
	switch opt.OrderBy {
	case "name":
		order = "order by t.name " + opt.Direction()
	case "createdAt":
		order = "order by t.created_at " + opt.Direction()
	}

	var count int64
	if err := s.Pool.QueryRow(ctx, `
		select count(*) from team t join team_user tu on tu.team_id = t.team_id
		where t.deleted_at is null and tu.user_id = $1`+search, args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		select t.team_id::text, t.name, t.access_code, t.logo_url, t.two_factor_required,
			t.created_at, t.updated_at, t.deleted_at,
			(select count(*) from website w where w.team_id = t.team_id and w.deleted_at is null),
			(select count(*) from team_user m join "user" u on u.user_id = m.user_id
			   where m.team_id = t.team_id and u.deleted_at is null)
		from team t join team_user tu on tu.team_id = t.team_id
		where t.deleted_at is null and tu.user_id = $1%s
		%s limit $%d offset $%d`, search, order, limitArg, offsetArg),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()

	data := []map[string]any{}
	for rows.Next() {
		var (
			id, name                        string
			accessCode, logoURL             *string
			twoFactorRequired               bool
			createdAt, updatedAt, deletedAt *models.Time
			websiteCount, memberCount       int64
		)
		if err := rows.Scan(&id, &name, &accessCode, &logoURL, &twoFactorRequired,
			&createdAt, &updatedAt, &deletedAt, &websiteCount, &memberCount); err != nil {
			return models.Page[map[string]any]{}, err
		}
		members, err := s.GetTeamMembers(ctx, id)
		if err != nil {
			return models.Page[map[string]any]{}, err
		}
		memberList := make([]map[string]any, 0, len(members))
		callerRole := ""
		for _, m := range members {
			entry := map[string]any{
				"id": m.ID, "teamId": m.TeamID, "userId": m.UserID, "role": m.Role,
				"createdAt": m.CreatedAt, "updatedAt": m.UpdatedAt,
			}
			if u, _ := s.GetUser(ctx, m.UserID, false); u != nil {
				entry["user"] = map[string]any{"id": u.ID, "username": u.Username}
			}
			if m.UserID == userID {
				callerRole = m.Role
			}
			memberList = append(memberList, entry)
		}
		team := map[string]any{
			"id": id, "name": name, "accessCode": accessCode, "logoUrl": logoURL,
			"twoFactorRequired": twoFactorRequired, "createdAt": createdAt,
			"updatedAt": updatedAt, "deletedAt": deletedAt, "members": memberList,
			"_count": map[string]any{"websites": websiteCount, "members": memberCount},
		}
		if !hasTeamUpdate(callerRole) {
			delete(team, "accessCode")
		}
		data = append(data, team)
	}
	if err := rows.Err(); err != nil {
		return models.Page[map[string]any]{}, err
	}

	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	if opt.Search != "" {
		page.Search = opt.Search
	}
	return page, nil
}

func hasTeamUpdate(role string) bool {
	switch role {
	case "team-owner", "team-manager", "admin":
		return true
	}
	return false
}

// CreateTeam mirrors createTeam(): insert team + owner membership atomically.
func (s *Store) CreateTeam(ctx context.Context, id, name, accessCode, ownerID string) (*models.Team, error) {
	var team *models.Team
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			insert into team (team_id, name, access_code, created_at, updated_at)
			values ($1, $2, $3, now(), now())
			returning `+teamColumns, id, name, accessCode)
		t, err := scanTeam(row)
		if err != nil {
			return err
		}
		team = t
		_, err = tx.Exec(ctx, `
			insert into team_user (team_user_id, team_id, user_id, role, created_at, updated_at)
			values ($1, $2, $3, 'team-owner', now(), now())`, newUUIDString(), id, ownerID)
		return err
	})
	return team, err
}

func (s *Store) UpdateTeam(ctx context.Context, id string, name, accessCode *string) (*models.Team, error) {
	row := s.Pool.QueryRow(ctx, `
		update team set name = coalesce($2, name), access_code = coalesce($3, access_code), updated_at = now()
		where team_id = $1
		returning `+teamColumns, id, name, accessCode)
	return scanTeam(row)
}

// DeleteTeam mirrors deleteTeam(): delete the team's websites (with all their
// analytics), then memberships, shares, links, pixels, boards, and the team.
func (s *Store) DeleteTeam(ctx context.Context, id string) error {
	rows, err := s.Pool.Query(ctx, `select website_id::text from website where team_id = $1 and deleted_at is null`, id)
	if err != nil {
		return err
	}
	var websiteIDs []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			rows.Close()
			return err
		}
		websiteIDs = append(websiteIDs, w)
	}
	rows.Close()
	for _, w := range websiteIDs {
		if err := s.DeleteWebsite(ctx, w, false); err != nil {
			return err
		}
	}
	return s.Tx(ctx, func(tx pgx.Tx) error {
		steps := []string{
			`delete from share where entity_id in (select link_id from link where team_id = $1
				union select pixel_id from pixel where team_id = $1
				union select board_id from board where team_id = $1)`,
			`delete from link where team_id = $1`,
			`delete from pixel where team_id = $1`,
			`delete from board where team_id = $1`,
			`delete from team_user where team_id = $1`,
			`delete from team where team_id = $1`,
		}
		for _, q := range steps {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) CreateTeamUser(ctx context.Context, userID, teamID, role string) (*models.TeamUser, error) {
	var tu models.TeamUser
	err := s.Pool.QueryRow(ctx, `
		insert into team_user (team_user_id, team_id, user_id, role, created_at, updated_at)
		values ($1, $2, $3, $4, now(), now())
		returning team_user_id::text, team_id::text, user_id::text, role, created_at, updated_at`,
		newUUIDString(), teamID, userID, role).
		Scan(&tu.ID, &tu.TeamID, &tu.UserID, &tu.Role, &tu.CreatedAt, &tu.UpdatedAt)
	return &tu, err
}

func (s *Store) UpdateTeamUser(ctx context.Context, teamUserID, role string) (*models.TeamUser, error) {
	var tu models.TeamUser
	err := s.Pool.QueryRow(ctx, `
		update team_user set role = $2, updated_at = now() where team_user_id = $1
		returning team_user_id::text, team_id::text, user_id::text, role, created_at, updated_at`, teamUserID, role).
		Scan(&tu.ID, &tu.TeamID, &tu.UserID, &tu.Role, &tu.CreatedAt, &tu.UpdatedAt)
	return &tu, err
}

func (s *Store) DeleteTeamUser(ctx context.Context, teamID, userID string) error {
	_, err := s.Pool.Exec(ctx, `delete from team_user where team_id = $1 and user_id = $2`, teamID, userID)
	return err
}

// FindTeamByAccessCode mirrors findTeam({where:{accessCode,deletedAt:null}}).
func (s *Store) FindTeamByAccessCode(ctx context.Context, accessCode string) (*models.Team, error) {
	return scanTeam(s.Pool.QueryRow(ctx, `
		select `+teamColumns+` from team where access_code = $1 and deleted_at is null`, accessCode))
}

// GetTeamUsers mirrors getTeamUsers(): members with live users, ordered by
// createdAt asc.
func (s *Store) GetTeamUsers(ctx context.Context, teamID string, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	args := []any{teamID}
	if opt.Search != "" {
		search = " and u.username ilike $2"
		args = append(args, "%"+escapeLike(opt.Search)+"%")
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `
		select count(*) from team_user tu join "user" u on u.user_id = tu.user_id
		where tu.team_id = $1 and u.deleted_at is null`+search, args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		select tu.team_user_id::text, tu.team_id::text, tu.user_id::text, tu.role, tu.created_at, tu.updated_at,
			u.username
		from team_user tu join "user" u on u.user_id = tu.user_id
		where tu.team_id = $1 and u.deleted_at is null%s
		order by tu.created_at asc limit $%d offset $%d`, search, limitArg, offsetArg),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			id, teamID, userID, role, username string
			created, updated                   *models.Time
		)
		if err := rows.Scan(&id, &teamID, &userID, &role, &created, &updated, &username); err != nil {
			return models.Page[map[string]any]{}, err
		}
		data = append(data, map[string]any{
			"id": id, "teamId": teamID, "userId": userID, "role": role,
			"createdAt": created, "updatedAt": updated,
			"user": map[string]any{"id": userID, "username": username},
		})
	}
	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	return page, rows.Err()
}

// GetAnyTeam mirrors getTeams() for the admin listing: every team, with members
// (including user) and the two counts, ordered by createdAt desc.
func (s *Store) GetAnyTeam(ctx context.Context, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	var args []any
	if opt.Search != "" {
		args = append(args, "%"+escapeLike(opt.Search)+"%")
		search = " where t.name ilike $1"
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from team t`+search, args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	order := "order by t.created_at desc"
	switch opt.OrderBy {
	case "name":
		order = "order by t.name " + opt.Direction()
	case "createdAt":
		order = "order by t.created_at " + opt.Direction()
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		select t.team_id::text, t.name, t.access_code, t.logo_url, t.two_factor_required,
			t.created_at, t.updated_at, t.deleted_at,
			(select count(*) from website w where w.team_id = t.team_id and w.deleted_at is null),
			(select count(*) from team_user m join "user" u on u.user_id = m.user_id
			   where m.team_id = t.team_id and u.deleted_at is null)
		from team t%s %s limit $%d offset $%d`, search, order, limitArg, offsetArg),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			id, name                        string
			accessCode, logoURL             *string
			twoFactorRequired               bool
			createdAt, updatedAt, deletedAt *models.Time
			websiteCount, memberCount       int64
		)
		if err := rows.Scan(&id, &name, &accessCode, &logoURL, &twoFactorRequired,
			&createdAt, &updatedAt, &deletedAt, &websiteCount, &memberCount); err != nil {
			return models.Page[map[string]any]{}, err
		}
		members, err := s.GetTeamMembers(ctx, id)
		if err != nil {
			return models.Page[map[string]any]{}, err
		}
		memberList := make([]map[string]any, 0, len(members))
		for _, m := range members {
			entry := map[string]any{
				"id": m.ID, "teamId": m.TeamID, "userId": m.UserID, "role": m.Role,
				"createdAt": m.CreatedAt, "updatedAt": m.UpdatedAt,
			}
			if u, _ := s.GetUser(ctx, m.UserID, false); u != nil {
				entry["user"] = map[string]any{"id": u.ID, "username": u.Username}
			}
			memberList = append(memberList, entry)
		}
		data = append(data, map[string]any{
			"id": id, "name": name, "accessCode": accessCode, "logoUrl": logoURL,
			"twoFactorRequired": twoFactorRequired, "createdAt": createdAt,
			"updatedAt": updatedAt, "deletedAt": deletedAt, "members": memberList,
			"_count": map[string]any{"websites": websiteCount, "members": memberCount},
		})
	}
	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	return page, rows.Err()
}

// GetAnyWebsites mirrors getWebsites() for the admin listing: every website with
// user and team (owner members only). Soft-deleted rows are excluded.
func (s *Store) GetAnyWebsites(ctx context.Context, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	var args []any
	if opt.Search != "" {
		v := "%" + escapeLike(opt.Search) + "%"
		args = append(args, v)
		search = fmt.Sprintf(" and (w.name ilike $%d or w.domain ilike $%d)", len(args), len(args))
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from website w where w.deleted_at is null`+search, args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	order := "order by w.created_at desc"
	switch opt.OrderBy {
	case "name":
		order = "order by w.name " + opt.Direction()
	case "domain":
		order = "order by w.domain " + opt.Direction()
	case "createdAt":
		order = "order by w.created_at " + opt.Direction()
	}
	// getWebsites() runs attachShareIdToWebsites(), so every admin row carries the
	// latest share slug as `shareId` (null when the website has no share).
	shareByWebsite := map[string]string{}
	slugRows, err := s.Pool.Query(ctx, `
		select distinct on (entity_id) entity_id::text, slug
		from share order by entity_id, created_at desc`)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	for slugRows.Next() {
		var entityID, slug string
		if err := slugRows.Scan(&entityID, &slug); err != nil {
			slugRows.Close()
			return models.Page[map[string]any]{}, err
		}
		shareByWebsite[entityID] = slug
	}
	slugRows.Close()
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		select w.website_id::text, w.name, w.domain, w.reset_at, w.user_id::text, w.team_id::text,
			w.created_by::text, w.created_at, w.updated_at, w.deleted_at, w.recorder_enabled, w.replay_config,
			u.username, u.user_id::text, t.name
		from website w
		left join "user" u on u.user_id = w.user_id and u.deleted_at is null
		left join team t on t.team_id = w.team_id and t.deleted_at is null
		where w.deleted_at is null%s
		%s limit $%d offset $%d`, search, order, limitArg, offsetArg),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			w                 models.Website
			config            []byte
			username, ownerID *string
			teamName          *string
		)
		if err := rows.Scan(&w.ID, &w.Name, &w.Domain, &w.ResetAt, &w.UserID, &w.TeamID, &w.CreatedBy,
			&w.CreatedAt, &w.UpdatedAt, &w.DeletedAt, &w.RecorderEnabled, &config, &username, &ownerID, &teamName); err != nil {
			return models.Page[map[string]any]{}, err
		}
		raw, _ := json.Marshal(w)
		var entry map[string]any
		_ = json.Unmarshal(raw, &entry)
		if slug, ok := shareByWebsite[w.ID]; ok {
			entry["shareId"] = slug
		} else {
			entry["shareId"] = nil
		}
		if username != nil && ownerID != nil {
			entry["user"] = map[string]any{"id": *ownerID, "username": *username}
		} else {
			entry["user"] = nil
		}
		if w.TeamID != nil && teamName != nil {
			members, err := s.GetTeamMembers(ctx, *w.TeamID)
			if err != nil {
				return models.Page[map[string]any]{}, err
			}
			owners := []map[string]any{}
			for _, m := range members {
				if m.Role == "team-owner" {
					owners = append(owners, map[string]any{
						"id": m.ID, "teamId": m.TeamID, "userId": m.UserID, "role": m.Role,
						"createdAt": m.CreatedAt, "updatedAt": m.UpdatedAt,
					})
				}
			}
			entry["team"] = map[string]any{
				"id": *w.TeamID, "name": *teamName, "members": owners,
			}
		} else {
			entry["team"] = nil
		}
		data = append(data, entry)
	}
	return models.NewPage(data, count, opt.PageNumber(), opt.Size()), rows.Err()
}

// GetAnyUsers mirrors getUsers() for the admin listing: every live user with a
// website count, password omitted, ordered by createdAt desc.
func (s *Store) GetAnyUsers(ctx context.Context, opt ListOptions) (models.Page[map[string]any], error) {
	search := ""
	var args []any
	if opt.Search != "" {
		args = append(args, "%"+escapeLike(opt.Search)+"%")
		search = " and username ilike $1"
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from "user" where deleted_at is null`+search, args...).Scan(&count); err != nil {
		return models.Page[map[string]any]{}, err
	}
	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	order := "order by created_at desc"
	switch opt.OrderBy {
	case "username":
		order = "order by username " + opt.Direction()
	case "role":
		order = "order by role " + opt.Direction()
	case "createdAt":
		order = "order by created_at " + opt.Direction()
	}
	rows, err := s.Pool.Query(ctx, fmt.Sprintf(`
		select user_id::text, username, role, logo_url, display_name, two_factor_required,
			created_at, updated_at, deleted_at,
			(select count(*) from website w where w.user_id = "user".user_id and w.deleted_at is null)
		from "user" where deleted_at is null%s
		%s limit $%d offset $%d`, search, order, limitArg, offsetArg),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return models.Page[map[string]any]{}, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			id, username, role              string
			logoURL, displayName            *string
			twoFactorRequired               bool
			createdAt, updatedAt, deletedAt *models.Time
			websiteCount                    int64
		)
		if err := rows.Scan(&id, &username, &role, &logoURL, &displayName, &twoFactorRequired,
			&createdAt, &updatedAt, &deletedAt, &websiteCount); err != nil {
			return models.Page[map[string]any]{}, err
		}
		data = append(data, map[string]any{
			"id": id, "username": username, "role": role, "logoUrl": logoURL,
			"displayName": displayName, "twoFactorRequired": twoFactorRequired,
			"createdAt": createdAt, "updatedAt": updatedAt, "deletedAt": deletedAt,
			"_count": map[string]any{"websites": websiteCount},
		})
	}
	page := models.NewPage(data, count, opt.PageNumber(), opt.Size())
	// sanitizeSortFilters falls back to createdAt, and pagedQuery echoes the
	// sanitized orderBy plus the search term.
	page.OrderBy = "createdAt"
	for _, field := range []string{"username", "role", "createdAt"} {
		if opt.OrderBy == field {
			page.OrderBy = field
		}
	}
	page.Search = opt.Search
	return page, rows.Err()
}
