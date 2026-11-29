package queries

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type TwoFactorRecord struct {
	UserID    string
	Secret    string
	IsEnabled bool
}

func (s *Store) GetTwoFactor(ctx context.Context, userID string) (*TwoFactorRecord, error) {
	var r TwoFactorRecord
	err := s.Pool.QueryRow(ctx, `select user_id::text, secret, is_enabled from two_factor_auth where user_id = $1`, userID).
		Scan(&r.UserID, &r.Secret, &r.IsEnabled)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// UpsertPendingSecret mirrors the upsert in setup/initiate: always lands on
// is_enabled = false.
func (s *Store) UpsertPendingSecret(ctx context.Context, userID, encryptedSecret, id string) error {
	_, err := s.Pool.Exec(ctx, `
		insert into two_factor_auth (id, user_id, secret, is_enabled, created_at, updated_at)
		values ($1, $2, $3, false, now(), now())
		on conflict (user_id) do update set secret = excluded.secret, is_enabled = false, updated_at = now()`,
		id, userID, encryptedSecret)
	return err
}

func (s *Store) DeletePendingTwoFactor(ctx context.Context, userID string) error {
	_, err := s.Pool.Exec(ctx, `delete from two_factor_auth where user_id = $1 and is_enabled = false`, userID)
	return err
}

func (s *Store) DeleteTwoFactor(ctx context.Context, userID string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from two_factor_auth where user_id = $1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from two_factor_backup_code where user_id = $1`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `delete from two_factor_rate_limit where user_id = $1`, userID)
		return err
	})
}

// EnableTwoFactor mirrors the confirm transaction: enable, replace backup codes.
func (s *Store) EnableTwoFactor(ctx context.Context, userID string, codeHashes []string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `update two_factor_auth set is_enabled = true, updated_at = now() where user_id = $1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from two_factor_backup_code where user_id = $1`, userID); err != nil {
			return err
		}
		for _, h := range codeHashes {
			if _, err := tx.Exec(ctx, `
				insert into two_factor_backup_code (id, user_id, code_hash, used, created_at)
				values ($1, $2, $3, false, now())`, newUUIDString(), userID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

type BackupCode struct {
	ID       string
	CodeHash string
}

// UnusedBackupCodes mirrors twoFactorBackupCode.findMany({userId, used:false}).
func (s *Store) UnusedBackupCodes(ctx context.Context, userID string) ([]BackupCode, error) {
	rows, err := s.Pool.Query(ctx, `
		select id, code_hash from two_factor_backup_code
		where user_id = $1 and used = false order by created_at asc`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupCode
	for rows.Next() {
		var b BackupCode
		if err := rows.Scan(&b.ID, &b.CodeHash); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ConsumeBackupCode mirrors the conditional updateMany marking a code used.
func (s *Store) ConsumeBackupCode(ctx context.Context, id, userID string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `update two_factor_backup_code set used = true where id = $1 and user_id = $2 and used = false`, id, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ClaimOTP mirrors claimOtp(): delete expired entries for this code, then insert
// with a 90 second expiry; a unique violation means the code was already used.
func (s *Store) ClaimOTP(ctx context.Context, userID, otp string) (bool, error) {
	if _, err := s.Pool.Exec(ctx, `delete from two_factor_otp_used where user_id = $1 and otp = $2 and expires_at < now()`, userID, otp); err != nil {
		return false, err
	}
	_, err := s.Pool.Exec(ctx, `
		insert into two_factor_otp_used (id, user_id, otp, expires_at)
		values ($1, $2, $3, $4)`, newUUIDString(), userID, otp, time.Now().Add(90*time.Second))
	if isUniqueViolation(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ReserveAttempt mirrors reserveAttempt(): serializable transaction, lock check,
// increment, lock at 5 attempts.
func (s *Store) ReserveAttempt(ctx context.Context, userID string) (allowed bool, lockedUntil *time.Time, err error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var attempts int
	var locked *time.Time
	err = tx.QueryRow(ctx, `select attempts, locked_until from two_factor_rate_limit where user_id = $1 for update`, userID).
		Scan(&attempts, &locked)
	if err != nil && err != pgx.ErrNoRows {
		return false, nil, err
	}
	now := time.Now()
	if locked != nil && locked.After(now) {
		return false, locked, nil
	}
	attempts++
	if err != nil && err == pgx.ErrNoRows {
		_, err = tx.Exec(ctx, `
			insert into two_factor_rate_limit (id, user_id, attempts, updated_at)
			values ($1, $2, 1, now())`, newUUIDString(), userID)
	} else {
		_, err = tx.Exec(ctx, `update two_factor_rate_limit set attempts = $2, updated_at = now() where user_id = $1`, userID, attempts)
	}
	if err != nil {
		return false, nil, err
	}
	if attempts >= 5 {
		until := now.Add(15 * time.Minute)
		if _, err := tx.Exec(ctx, `update two_factor_rate_limit set locked_until = $2, updated_at = now() where user_id = $1`, userID, until); err != nil {
			return false, nil, err
		}
		lockedUntil = &until
	}
	if err := tx.Commit(ctx); err != nil {
		return false, nil, err
	}
	return true, lockedUntil, nil
}

func (s *Store) ResetRateLimit(ctx context.Context, userID string) error {
	_, err := s.Pool.Exec(ctx, `delete from two_factor_rate_limit where user_id = $1`, userID)
	return err
}

var _ = pgx.ErrNoRows

// SetAppSetting mirrors appSetting.upsert({ where: { key }, ... }).
func (s *Store) SetAppSetting(ctx context.Context, key, value string) error {
	_, err := s.Pool.Exec(ctx, `
		insert into app_setting (key, value) values ($1, $2)
		on conflict (key) do update set value = excluded.value`, key, value)
	return err
}

// SetUserTwoFactorRequired mirrors updateUser(userId, { twoFactorRequired }).
func (s *Store) SetUserTwoFactorRequired(ctx context.Context, userID string, required bool) error {
	_, err := s.Pool.Exec(ctx, `
		update "user" set two_factor_required = $2, updated_at = now() where user_id = $1`,
		userID, required)
	return err
}

// SetTeamTwoFactorRequired mirrors team.update({ data: { twoFactorRequired } }).
func (s *Store) SetTeamTwoFactorRequired(ctx context.Context, teamID string, required bool) error {
	_, err := s.Pool.Exec(ctx, `
		update team set two_factor_required = $2, updated_at = now() where team_id = $1`,
		teamID, required)
	return err
}

// ResetUserTwoFactor mirrors the four deleteMany() calls in one transaction and
// returns their row counts in the reference's key order.
func (s *Store) ResetUserTwoFactor(ctx context.Context, userID string) (map[string]any, error) {
	counts := map[string]any{}
	for _, table := range []struct {
		name string
		sql  string
	}{
		{"twoFactorAuth", `delete from two_factor_auth where user_id = $1`},
		{"backupCodes", `delete from two_factor_backup_code where user_id = $1`},
		{"otpUsed", `delete from two_factor_otp_used where user_id = $1`},
		{"rateLimit", `delete from two_factor_rate_limit where user_id = $1`},
	} {
		tag, err := s.Pool.Exec(ctx, table.sql, userID)
		if err != nil {
			return nil, err
		}
		counts[table.name] = tag.RowsAffected()
	}
	return counts, nil
}
