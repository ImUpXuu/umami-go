package queries

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Execer is satisfied by both *pgxpool.Pool and pgx.Tx, so every ingest write can
// run standalone or inside the single transaction Collect uses.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type SessionRow struct {
	ID         string
	WebsiteID  string
	Browser    *string
	OS         *string
	Device     *string
	Screen     *string
	Language   *string
	Country    *string
	Region     *string
	City       *string
	DistinctID *string
	CreatedAt  time.Time
}

// CreateSession mirrors createSession(): ON CONFLICT (session_id) DO NOTHING.
func (s *Store) CreateSession(ctx context.Context, r SessionRow) error {
	return CreateSessionOn(ctx, s.Pool, r)
}

// CreateSessionOn runs the session upsert on an arbitrary executor (pool or tx).
func CreateSessionOn(ctx context.Context, db Execer, r SessionRow) error {
	_, err := db.Exec(ctx, `
		insert into session (session_id, website_id, browser, os, device, screen, language,
			country, region, city, distinct_id, created_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		on conflict (session_id) do nothing`,
		r.ID, r.WebsiteID, r.Browser, r.OS, r.Device, r.Screen, r.Language,
		r.Country, r.Region, r.City, r.DistinctID, r.CreatedAt)
	return err
}

type EventRow struct {
	ID             string
	WebsiteID      string
	SessionID      string
	VisitID        string
	CreatedAt      time.Time
	URLPath        string
	URLQuery       *string
	UTMSource      *string
	UTMMedium      *string
	UTMCampaign    *string
	UTMContent     *string
	UTMTerm        *string
	ReferrerPath   *string
	ReferrerQuery  *string
	ReferrerDomain *string
	PageTitle      *string
	Gclid          *string
	Fbclid         *string
	Msclkid        *string
	Ttclid         *string
	Lifatid        *string
	Twclid         *string
	EventType      int
	EventName      *string
	Tag            *string
	Hostname       *string
	LCP            *float64
	INP            *float64
	CLS            *float64
	FCP            *float64
	TTFB           *float64
}

// CreateEvent mirrors saveEvent()'s relational insert.
func (s *Store) CreateEvent(ctx context.Context, e EventRow) error {
	return CreateEventOn(ctx, s.Pool, e)
}

// CreateEventOn runs the event insert on an arbitrary executor (pool or tx).
func CreateEventOn(ctx context.Context, db Execer, e EventRow) error {
	_, err := db.Exec(ctx, `
		insert into website_event (
			event_id, website_id, session_id, visit_id, created_at, url_path, url_query,
			utm_source, utm_medium, utm_campaign, utm_content, utm_term,
			referrer_path, referrer_query, referrer_domain, page_title,
			gclid, fbclid, msclkid, ttclid, li_fat_id, twclid,
			event_type, event_name, tag, hostname, lcp, inp, cls, fcp, ttfb
		) values (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,
			$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31
		)`,
		e.ID, e.WebsiteID, e.SessionID, e.VisitID, e.CreatedAt, e.URLPath, e.URLQuery,
		e.UTMSource, e.UTMMedium, e.UTMCampaign, e.UTMContent, e.UTMTerm,
		e.ReferrerPath, e.ReferrerQuery, e.ReferrerDomain, e.PageTitle,
		e.Gclid, e.Fbclid, e.Msclkid, e.Ttclid, e.Lifatid, e.Twclid,
		e.EventType, e.EventName, e.Tag, e.Hostname, e.LCP, e.INP, e.CLS, e.FCP, e.TTFB)
	return err
}

type EventDataRow struct {
	ID             string
	WebsiteID      string
	WebsiteEventID string
	DataKey        string
	StringValue    *string
	NumberValue    *float64
	DateValue      *time.Time
	DataType       int
	CreatedAt      time.Time
}

func (s *Store) CreateEventData(ctx context.Context, rows []EventDataRow) error {
	return CreateEventDataOn(ctx, s.Pool, rows)
}

// CreateEventDataOn runs the event_data inserts on an arbitrary executor.
func CreateEventDataOn(ctx context.Context, db Execer, rows []EventDataRow) error {
	for _, r := range rows {
		if _, err := db.Exec(ctx, `
			insert into event_data (event_data_id, website_id, website_event_id, data_key,
				string_value, number_value, date_value, data_type, created_at)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			r.ID, r.WebsiteID, r.WebsiteEventID, r.DataKey, r.StringValue, r.NumberValue,
			r.DateValue, r.DataType, r.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertSessionData(ctx context.Context, r EventDataRow, sessionID string, distinctID *string) error {
	return UpsertSessionDataOn(ctx, s.Pool, r, sessionID, distinctID)
}

// UpsertSessionDataOn runs the session_data upsert on an arbitrary executor.
func UpsertSessionDataOn(ctx context.Context, db Execer, r EventDataRow, sessionID string, distinctID *string) error {
	_, err := db.Exec(ctx, `
		insert into session_data (session_data_id, website_id, session_id, data_key,
			string_value, number_value, date_value, data_type, distinct_id, created_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9, coalesce($10, now()))
		on conflict (session_id, data_key) do update set
			website_id = excluded.website_id,
			string_value = excluded.string_value,
			number_value = excluded.number_value,
			date_value = excluded.date_value,
			data_type = excluded.data_type,
			distinct_id = excluded.distinct_id,
			created_at = coalesce($10, session_data.created_at)`,
		r.ID, r.WebsiteID, sessionID, r.DataKey, r.StringValue, r.NumberValue,
		r.DateValue, r.DataType, distinctID, r.CreatedAt)
	return err
}

func (s *Store) SaveSessionLink(ctx context.Context, websiteID, sessionID, distinctID string, createdAt time.Time) error {
	return SaveSessionLinkOn(ctx, s.Pool, websiteID, sessionID, distinctID, createdAt)
}

// SaveSessionLinkOn runs the session_link insert on an arbitrary executor.
func SaveSessionLinkOn(ctx context.Context, db Execer, websiteID, sessionID, distinctID string, createdAt time.Time) error {
	_, err := db.Exec(ctx, `
		insert into session_link (website_id, session_id, distinct_id, created_at)
		values ($1,$2,$3,$4)
		on conflict (website_id, distinct_id, session_id) do nothing`,
		websiteID, sessionID, distinctID, createdAt)
	return err
}

func (s *Store) UpdateSessionDistinctID(ctx context.Context, websiteID, sessionID, distinctID string) error {
	return UpdateSessionDistinctIDOn(ctx, s.Pool, websiteID, sessionID, distinctID)
}

// UpdateSessionDistinctIDOn runs the distinct-id update on an arbitrary executor.
func UpdateSessionDistinctIDOn(ctx context.Context, db Execer, websiteID, sessionID, distinctID string) error {
	_, err := db.Exec(ctx, `
		update session set distinct_id = $3
		where website_id = $1 and session_id = $2 and coalesce(distinct_id, '') = ''`,
		websiteID, sessionID, distinctID)
	return err
}

// RevenueRow is one `revenue` insert (src/queries/sql/events/saveRevenue.ts).
type RevenueRow struct {
	ID        string
	WebsiteID string
	SessionID string
	EventID   string
	EventName string
	Currency  string
	Revenue   float64
	CreatedAt time.Time
}

// CreateRevenue mirrors saveRevenue()'s relational insert. The revenue column is
// numeric(19,4), so Postgres rounds exactly like the reference's single-row
// insert does.
func (s *Store) CreateRevenue(ctx context.Context, r RevenueRow) error {
	return CreateRevenueOn(ctx, s.Pool, r)
}

// CreateRevenueOn runs the revenue insert on an arbitrary executor.
func CreateRevenueOn(ctx context.Context, db Execer, r RevenueRow) error {
	_, err := db.Exec(ctx, `
		insert into revenue (revenue_id, website_id, session_id, event_id, event_name,
			currency, revenue, created_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8)`,
		r.ID, r.WebsiteID, r.SessionID, r.EventID, r.EventName, r.Currency, r.Revenue, r.CreatedAt)
	return err
}

// ClaimAnonymousSession ports tryClaimAnonymousSession.ts: serialise claims for
// one session with a transaction-level advisory lock, then reuse the session
// only when nobody else has linked a different identity to it.
//
// The lock key is the reference's exact expression:
//
//	('x' || substr(replace($1, '-', ''), 1, 16))::bit(64)::bigint
//
// which takes the first 8 bytes of the UUID in hex.
func (s *Store) ClaimAnonymousSession(ctx context.Context, websiteID, sessionID, distinctID string, createdAt time.Time) (bool, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`select pg_advisory_xact_lock(('x' || substr(replace($1, '-', ''), 1, 16))::bit(64)::bigint)`,
		sessionID); err != nil {
		return false, err
	}

	existing := map[string]bool{}
	rows, err := tx.Query(ctx, `
		select distinct_id from session_link
		where website_id = $1::uuid and session_id = $2::uuid`, websiteID, sessionID)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var id *string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		if id != nil {
			existing[*id] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}

	var sessionDistinctID *string
	if err := tx.QueryRow(ctx, `
		select distinct_id from session
		where website_id = $1::uuid and session_id = $2::uuid`,
		websiteID, sessionID).Scan(&sessionDistinctID); err != nil && err != pgx.ErrNoRows {
		return false, err
	}
	if sessionDistinctID != nil && *sessionDistinctID != "" {
		existing[*sessionDistinctID] = true
	}

	canReuse := len(existing) == 0
	for id := range existing {
		if id != distinctID {
			canReuse = false
		}
	}
	if canReuse {
		if _, err := tx.Exec(ctx, `
			insert into session_link (website_id, session_id, distinct_id, created_at)
			values ($1::uuid, $2::uuid, $3, $4)
			on conflict (website_id, distinct_id, session_id) do nothing`,
			websiteID, sessionID, distinctID, createdAt); err != nil {
			return false, err
		}
	}
	return canReuse, tx.Commit(ctx)
}
