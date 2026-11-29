package queries

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

// websiteColumns mirrors the Prisma select order in src/queries/prisma/website.ts.
const websiteColumns = `
	website_id::text, name, domain, reset_at, user_id::text, team_id::text, created_by::text,
	created_at, updated_at, deleted_at, recorder_enabled, replay_config`

func scanWebsite(row pgx.Row) (*models.Website, error) {
	var (
		w            models.Website
		replayConfig []byte
	)
	err := row.Scan(
		&w.ID, &w.Name, &w.Domain, &w.ResetAt, &w.UserID, &w.TeamID, &w.CreatedBy,
		&w.CreatedAt, &w.UpdatedAt, &w.DeletedAt, &w.RecorderEnabled, &replayConfig,
	)
	if err != nil {
		return nil, err
	}
	if replayConfig != nil {
		w.ReplayConfig = json.RawMessage(replayConfig)
	}
	return &w, nil
}

// GetWebsite mirrors getWebsite(): a non-UUID id is simply "not found".
func (s *Store) GetWebsite(ctx context.Context, id string) (*models.Website, error) {
	if !isUUID(id) {
		return nil, nil
	}
	row := s.Pool.QueryRow(ctx, `
		select `+websiteColumns+`
		from website
		where website_id = $1`, id)
	w, err := scanWebsite(row)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return w, nil
}

// GetWebsiteWithShare mirrors getWebsite(): the row plus the latest share slug.
func (s *Store) GetWebsiteWithShare(ctx context.Context, id string) (*models.WebsiteWithShare, error) {
	w, err := s.GetWebsite(ctx, id)
	if err != nil || w == nil {
		return nil, err
	}
	slug, err := s.latestShareSlug(ctx, id)
	if err != nil {
		return nil, err
	}
	return &models.WebsiteWithShare{Website: *w, ShareID: slug}, nil
}

func (s *Store) latestShareSlug(ctx context.Context, entityID string) (*string, error) {
	var slug string
	err := s.Pool.QueryRow(ctx, `
		select slug from share
		where entity_id = $1
		order by created_at desc
		limit 1`, entityID).Scan(&slug)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &slug, nil
}

func (s *Store) CountWebsites(ctx context.Context, userID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `select count(*) from website where user_id = $1 and deleted_at is null`, userID).Scan(&n)
	return n, err
}

func (s *Store) CountTeamWebsites(ctx context.Context, teamID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `select count(*) from website where team_id = $1 and deleted_at is null`, teamID).Scan(&n)
	return n, err
}

// CreateWebsiteInput is the subset of the Prisma create payload the API supplies.
type CreateWebsiteInput struct {
	ID        string
	Name      string
	Domain    string
	UserID    *string
	TeamID    *string
	CreatedBy string
}

func (s *Store) CreateWebsite(ctx context.Context, in CreateWebsiteInput) (*models.Website, error) {
	var domain *string
	if in.Domain != "" {
		d := in.Domain
		domain = &d
	}
	row := s.Pool.QueryRow(ctx, `
		insert into website (website_id, name, domain, user_id, team_id, created_by, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, now(), now())
		returning `+websiteColumns,
		in.ID, in.Name, domain, in.UserID, in.TeamID, in.CreatedBy)
	return scanWebsite(row)
}

// UpdateWebsiteInput mirrors the mutable fields of POST /api/websites/{id}.
type UpdateWebsiteInput struct {
	Name            *string
	Domain          *string
	ReplayConfig    map[string]any
	RecorderEnabled bool
	SetReplayConfig bool
}

// UpdateWebsite mirrors updateWebsite(): always stamps updated_at (Prisma @updatedAt).
func (s *Store) UpdateWebsite(ctx context.Context, id string, in UpdateWebsiteInput) (*models.Website, error) {
	row := s.Pool.QueryRow(ctx, `
		update website set
			name = coalesce($2, name),
			domain = coalesce($3, domain),
			replay_config = case when $4 then $5::jsonb else replay_config end,
			recorder_enabled = case when $4 then $6 else recorder_enabled end,
			updated_at = now()
		where website_id = $1
		returning `+websiteColumns,
		id, in.Name, in.Domain, in.SetReplayConfig, replayJSON(in.ReplayConfig), in.RecorderEnabled)
	return scanWebsite(row)
}

func replayJSON(m map[string]any) []byte {
	if m == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// DeleteWebsite mirrors deleteWebsite(): dependent analytics rows first, then
// reports/segments/annotations/shares, then a hard delete (self-hosted) or a
// soft delete (cloud mode). Replay/heatmap tables are included because the
// reference deletes them too, even though the feature itself is out of scope.
func (s *Store) DeleteWebsite(ctx context.Context, id string, cloudMode bool) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		steps := []string{
			`delete from session_replay_saved where website_id = $1`,
			`delete from session_replay where website_id = $1`,
			`delete from heatmap_event where website_id = $1`,
			`delete from revenue where website_id = $1`,
			`delete from error_event where website_id = $1`,
			`delete from error_issue where website_id = $1`,
			`delete from error_rate_limit where website_id = $1`,
			`delete from event_data where website_id = $1`,
			`delete from event_data using website_event
			   where event_data.website_event_id = website_event.event_id and website_event.website_id = $1`,
			`delete from session_data where website_id = $1`,
			`delete from session_link where website_id = $1`,
			`delete from website_event where website_id = $1`,
			`delete from session where website_id = $1`,
			`delete from report where website_id = $1`,
			`delete from segment where website_id = $1`,
			`delete from annotation where website_id = $1`,
			`delete from share where entity_id = $1`,
		}
		for _, q := range steps {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		if cloudMode {
			_, err := tx.Exec(ctx, `update website set deleted_at = now() where website_id = $1`, id)
			return err
		}
		_, err := tx.Exec(ctx, `delete from website where website_id = $1`, id)
		return err
	})
}

// ResetWebsite mirrors resetWebsite(): dependent analytics deleted, reset_at set.
func (s *Store) ResetWebsite(ctx context.Context, id string) (*models.Website, error) {
	var out *models.Website
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		steps := []string{
			`delete from session_replay_saved where website_id = $1`,
			`delete from session_replay where website_id = $1`,
			`delete from heatmap_event where website_id = $1`,
			`delete from revenue where website_id = $1`,
			`delete from error_event where website_id = $1`,
			`delete from error_issue where website_id = $1`,
			`delete from error_rate_limit where website_id = $1`,
			`delete from event_data where website_id = $1`,
			`delete from event_data using website_event
			   where event_data.website_event_id = website_event.event_id and website_event.website_id = $1`,
			`delete from session_data where website_id = $1`,
			`delete from session_link where website_id = $1`,
			`delete from website_event where website_id = $1`,
			`delete from session where website_id = $1`,
		}
		for _, q := range steps {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		row := tx.QueryRow(ctx, `
			update website set reset_at = now(), updated_at = now()
			where website_id = $1
			returning `+websiteColumns, id)
		w, err := scanWebsite(row)
		if err != nil {
			return err
		}
		out = w
		return nil
	})
	return out, err
}

// TransferWebsite mirrors transferWebsite(): the website plus single-website
// boards that point at it move together.
func (s *Store) TransferWebsite(ctx context.Context, id string, userID, teamID *string) (*models.Website, error) {
	var out *models.Website
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var curUser, curTeam *string
		if err := tx.QueryRow(ctx, `select user_id::text, team_id::text from website where website_id = $1`, id).
			Scan(&curUser, &curTeam); err != nil {
			return err
		}
		row := tx.QueryRow(ctx, `
			update website set user_id = $2, team_id = $3, updated_at = now()
			where website_id = $1
			returning `+websiteColumns, id, userID, teamID)
		w, err := scanWebsite(row)
		if err != nil {
			return err
		}
		out = w
		if curUser != nil || curTeam != nil {
			// Board parameters use Prisma JSON path filtering; the reference only moves
			// boards whose parameters.websiteId equals the website.
			if _, err := tx.Exec(ctx, `
				update board set user_id = $2, team_id = $3, updated_at = now()
				where type = 'website' and parameters->>'websiteId' = $1`,
				id, userID, teamID); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
