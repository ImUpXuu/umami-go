package queries

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// WebsiteDateRange mirrors getWebsiteDateRange(): min/max(created_at) with a
// 2000-01-01 floor, no resetAt filter.
func (s *Store) WebsiteDateRange(ctx context.Context, websiteID string) (map[string]any, error) {
	var start, end *time.Time
	err := s.Pool.QueryRow(ctx, `
		select min(created_at), max(created_at) from website_event
		where website_id = $1 and created_at >= $2`,
		websiteID, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).Scan(&start, &end)
	if err != nil {
		return nil, err
	}
	if start == nil && end == nil {
		return nil, nil
	}
	return map[string]any{"startDate": timePtr(start), "endDate": timePtr(end)}, nil
}

// ActiveVisitors mirrors getActiveVisitors(): distinct sessions in the last 5
// minutes, no event_type filter.
func (s *Store) ActiveVisitors(ctx context.Context, websiteID string) (map[string]any, error) {
	var count int64
	err := s.Pool.QueryRow(ctx, `
		select count(distinct session_id) from website_event
		where website_id = $1 and created_at >= $2`,
		websiteID, time.Now().Add(-5*time.Minute)).Scan(&count)
	if err != nil {
		return nil, err
	}
	return map[string]any{"visitors": count}, nil
}

// WebsiteListCharts mirrors getWebsiteListCharts() for the Postgres branch:
// 12-hour buckets labelled 'YYYY-MM-DD HH:00:00' in the requested timezone, plus
// the per-website distinct total from the GROUPING SETS subtotal row.
func (s *Store) WebsiteListCharts(ctx context.Context, websiteIDs []string, startDate, endDate time.Time, timezone string, eventType ...int) (map[string]WebsiteChart, error) {
	out := map[string]WebsiteChart{}
	if len(websiteIDs) == 0 {
		return out, nil
	}
	eventFilter := "event_type not in (2, 5)"
	if len(eventType) > 0 {
		eventFilter = fmt.Sprintf("event_type = %d", eventType[0])
	}
	bucketExpr := ""
	if timezone == "" || timezone == "UTC" {
		bucketExpr = `to_char(date_trunc('day', created_at) + floor(extract(hour from created_at) / 12) * interval '12 hour', 'YYYY-MM-DD HH24:00:00')`
	} else {
		bucketExpr = `to_char(date_trunc('day', created_at at time zone '` + timezone + `') + floor(extract(hour from created_at at time zone '` + timezone + `') / 12) * interval '12 hour', 'YYYY-MM-DD HH24:00:00')`
	}
	rows, err := s.Pool.Query(ctx, `
		select "websiteId", x, count(distinct session_id)::bigint as y
		from (
			select website_id::text as "websiteId", `+bucketExpr+` as x, session_id
			from website_event
			where website_id = any($1::uuid[])
			  and `+eventFilter+`
			  and created_at between $2 and $3
		) as events
		group by grouping sets (("websiteId", x), ("websiteId"))
		order by 1, 2`, websiteIDs, startDate, endDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	buckets := bucketKeys(startDate, endDate, timezone)
	index := map[string]int{}
	for i, b := range buckets {
		index[b] = i
	}
	for _, id := range websiteIDs {
		out[id] = WebsiteChart{Values: make([]int64, len(buckets))}
	}
	for rows.Next() {
		var (
			websiteID string
			x         *string
			y         int64
		)
		if err := rows.Scan(&websiteID, &x, &y); err != nil {
			return nil, err
		}
		chart, ok := out[websiteID]
		if !ok {
			continue
		}
		if x == nil || *x == "" {
			chart.Total = y
			out[websiteID] = chart
			continue
		}
		key := *x
		if len(key) > 19 {
			key = key[:19]
		}
		if i, ok := index[key]; ok {
			chart.Values[i] = y
			out[websiteID] = chart
		}
	}
	return out, rows.Err()
}

type WebsiteChart struct {
	Values []int64 `json:"values"`
	Total  int64   `json:"total"`
}

// bucketKeys mirrors getBucketKeys(): walk local days, two buckets per day,
// inclusive on both ends.
func bucketKeys(startDate, endDate time.Time, timezone string) []string {
	loc := time.UTC
	if timezone != "" && timezone != "UTC" {
		if l, err := time.LoadLocation(timezone); err == nil {
			loc = l
		}
	}
	startLocal := startDate.In(loc)
	endLocal := endDate.In(loc)
	startKey := bucketKey(startLocal)
	endKey := bucketKey(endLocal)
	var buckets []string
	day := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 0, 0, 0, 0, loc)
	endDay := time.Date(endLocal.Year(), endLocal.Month(), endLocal.Day(), 0, 0, 0, 0, loc)
	for !day.After(endDay) {
		for hour := 0; hour < 24; hour += 12 {
			key := day.Format("2006-01-02") + " " + pad2(hour) + ":00:00"
			if key >= startKey && key <= endKey {
				buckets = append(buckets, key)
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return buckets
}

func bucketKey(t time.Time) string {
	hour := t.Hour() / 12 * 12
	return t.Format("2006-01-02") + " " + pad2(hour) + ":00:00"
}

func pad2(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

var _ pgtype.Numeric
