package queries

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// TwoFactorEnabled mirrors the `twoFactorAuth.findUnique(...).isEnabled` lookup in
// src/lib/auth.ts.
func (s *Store) TwoFactorEnabled(ctx context.Context, userID string) (bool, error) {
	var enabled bool
	err := s.Pool.QueryRow(ctx, `select is_enabled from two_factor_auth where user_id = $1`, userID).Scan(&enabled)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	return enabled, err
}

// TwoFactorRequiredReason mirrors getTwoFactorRequiredReason(): global setting,
// then the user flag, then any team the user belongs to.
func (s *Store) TwoFactorRequiredReason(ctx context.Context, userID string) (string, error) {
	var globalVal string
	err := s.Pool.QueryRow(ctx, `select value from app_setting where key = 'twoFactorRequiredGlobal'`).Scan(&globalVal)
	if err == nil && globalVal == "true" {
		return "global", nil
	}
	var required bool
	if err := s.Pool.QueryRow(ctx, `select two_factor_required from "user" where user_id = $1`, userID).Scan(&required); err == nil && required {
		return "user", nil
	}
	var teamCount int
	if err := s.Pool.QueryRow(ctx, `
		select count(*) from team t
		join team_user tu on tu.team_id = t.team_id
		where tu.user_id = $1 and t.two_factor_required = true`, userID).Scan(&teamCount); err != nil {
		return "", err
	}
	if teamCount > 0 {
		return "team", nil
	}
	return "", nil
}
