package queries

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

const userColumns = `user_id::text, username, role, created_at, two_factor_required`

// GetUser mirrors getUser()/findUser(): soft-deleted users are hidden unless
// showDeleted is set, and the password is only selected when asked for.
func (s *Store) GetUser(ctx context.Context, id string, includePassword bool) (*models.User, error) {
	if !isUUID(id) {
		return nil, nil
	}
	cols := userColumns
	if includePassword {
		cols += `, password`
	}
	row := s.Pool.QueryRow(ctx, `select `+cols+` from "user" where user_id = $1 and deleted_at is null`, id)
	return scanUser(row, includePassword)
}

// GetUserByUsername mirrors getUserByUsername(): lookup is case-insensitive
// because the stored username is lowercased.
func (s *Store) GetUserByUsername(ctx context.Context, username string, includePassword, showDeleted bool) (*models.User, error) {
	cols := userColumns
	if includePassword {
		cols += `, password`
	}
	q := `select ` + cols + ` from "user" where username = $1`
	if !showDeleted {
		q += ` and deleted_at is null`
	}
	row := s.Pool.QueryRow(ctx, q, lower(username))
	return scanUser(row, includePassword)
}

func scanUser(row pgx.Row, includePassword bool) (*models.User, error) {
	var u models.User
	dest := []any{&u.ID, &u.Username, &u.Role, &u.CreatedAt, &u.TwoFactorRequired}
	if includePassword {
		dest = append(dest, &u.Password)
	}
	if err := row.Scan(dest...); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &u, nil
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// GetUserAny mirrors getUser(id, {showDeleted:true}) — used by isEntityIdInUse().
func (s *Store) GetUserAny(ctx context.Context, id string) (*models.User, error) {
	if !isUUID(id) {
		return nil, nil
	}
	row := s.Pool.QueryRow(ctx, `select `+userColumns+` from "user" where user_id = $1`, id)
	return scanUser(row, false)
}

// UpdateUserPassword mirrors updateUser(userId, {password}) and returns the
// Prisma select shape {id, username, role, createdAt}.
func (s *Store) UpdateUserPassword(ctx context.Context, id, passwordHash string) (*models.User, error) {
	var u models.User
	err := s.Pool.QueryRow(ctx, `
		update "user" set password = $2, updated_at = now() where user_id = $1
		returning user_id::text, username, role, created_at`, id, passwordHash).
		Scan(&u.ID, &u.Username, &u.Role, &u.CreatedAt)
	return &u, err
}

func (s *Store) UpdateUser(ctx context.Context, id string, username *string, passwordHash *string, role *string) (*models.User, error) {
	var u models.User
	err := s.Pool.QueryRow(ctx, `
		update "user" set
			username = coalesce($2, username),
			password = coalesce($3, password),
			role = coalesce($4, role),
			updated_at = now()
		where user_id = $1
		returning user_id::text, username, role, created_at`, id, username, passwordHash, role).
		Scan(&u.ID, &u.Username, &u.Role, &u.CreatedAt)
	return &u, err
}

func (s *Store) CreateUser(ctx context.Context, id, username, passwordHash, role string) (*models.User, error) {
	var u models.User
	err := s.Pool.QueryRow(ctx, `
		insert into "user" (user_id, username, password, role, created_at, updated_at)
		values ($1, $2, $3, $4, now(), now())
		returning user_id::text, username, role`, id, username, passwordHash, role).
		Scan(&u.ID, &u.Username, &u.Role)
	if isUniqueViolation(err) {
		return nil, ErrNotUnique
	}
	return &u, err
}

// DeleteUser mirrors deleteUser() for the self-hosted path: analytics rows of the
// user's websites, their owned teams (members/teams), reports, shares, links,
// pixels, boards, websites, then the user row itself.
func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	rows, err := s.Pool.Query(ctx, `
		select w.website_id::text from website w where w.user_id = $1
		union
		select w.website_id::text from website w
		join team_user tu on tu.team_id = w.team_id
		where tu.user_id = $1 and tu.role = 'team-owner'`, userID)
	if err != nil {
		return err
	}
	var websiteIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		websiteIDs = append(websiteIDs, id)
	}
	rows.Close()

	teamRows, err := s.Pool.Query(ctx, `
		select team_id::text from team_user where user_id = $1 and role = 'team-owner'`, userID)
	if err != nil {
		return err
	}
	var teamIDs []string
	for teamRows.Next() {
		var id string
		if err := teamRows.Scan(&id); err != nil {
			teamRows.Close()
			return err
		}
		teamIDs = append(teamIDs, id)
	}
	teamRows.Close()

	for _, w := range websiteIDs {
		if err := s.DeleteWebsite(ctx, w, false); err != nil {
			return err
		}
	}

	return s.Tx(ctx, func(tx pgx.Tx) error {
		steps := []struct {
			q    string
			args []any
		}{
			{`delete from team_user where team_id = any($1::uuid[]) or user_id = $2`, []any{teamIDs, userID}},
			{`delete from team where team_id = any($1::uuid[])`, []any{teamIDs}},
			{`delete from report where user_id = $1 or website_id = any($2::uuid[])`, []any{userID, websiteIDs}},
			{`delete from share where entity_id in (
				select link_id from link where user_id = $1
				union select pixel_id from pixel where user_id = $1
				union select board_id from board where user_id = $1)`, []any{userID}},
			{`delete from link where user_id = $1`, []any{userID}},
			{`delete from pixel where user_id = $1`, []any{userID}},
			{`delete from board where user_id = $1`, []any{userID}},
			{`delete from website where website_id = any($1::uuid[])`, []any{websiteIDs}},
			{`delete from "user" where user_id = $1`, []any{userID}},
		}
		for _, st := range steps {
			if _, err := tx.Exec(ctx, st.q, st.args...); err != nil {
				return err
			}
		}
		return nil
	})
}
