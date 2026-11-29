package queries

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/models"
)

// AnnotationRow is one annotation as the API returns it (Prisma's model fields,
// camelCased).
type AnnotationRow struct {
	ID        string       `json:"id"`
	WebsiteID string       `json:"websiteId"`
	UserID    *string      `json:"userId"`
	Date      models.Time  `json:"date"`
	AllDay    bool         `json:"allDay"`
	Note      string       `json:"note"`
	CreatedAt *models.Time `json:"createdAt"`
	UpdatedAt *models.Time `json:"updatedAt"`
}

const annotationCols = `annotation_id::text, website_id::text, user_id::text, date, all_day, note, created_at, updated_at`

func scanAnnotation(row interface{ Scan(...any) error }) (*AnnotationRow, error) {
	var a AnnotationRow
	if err := row.Scan(&a.ID, &a.WebsiteID, &a.UserID, &a.Date, &a.AllDay, &a.Note, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

// GetWebsiteAnnotation mirrors annotation.findFirst({ where: { id, websiteId } }).
func (s *Store) GetWebsiteAnnotation(ctx context.Context, websiteID, annotationID string) (*AnnotationRow, error) {
	row := s.Pool.QueryRow(ctx, `select `+annotationCols+` from annotation where annotation_id = $1 and website_id = $2`, annotationID, websiteID)
	a, err := scanAnnotation(row)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return a, nil
}

// WebsiteAnnotations mirrors getWebsiteAnnotations(): pagedQuery with
// `order by date desc`; startAt/endAt only reach SQL when both are given.
func (s *Store) WebsiteAnnotations(ctx context.Context, websiteID string, opt ListOptions, startDate, endDate *time.Time, search string) (map[string]any, error) {
	b := &SQLBuilder{}
	where := "website_id = " + b.Add(websiteID)
	if startDate != nil && endDate != nil {
		where += " and date >= " + b.Add(*startDate) + " and date <= " + b.Add(*endDate)
	}
	if search != "" {
		where += " and note ilike " + b.Add("%"+escapeLike(search)+"%")
	}
	rows, err := s.Pool.Query(ctx, `select `+annotationCols+` from annotation where `+where+`
		order by date desc limit $`+strconv.Itoa(len(b.Args())+1)+` offset $`+strconv.Itoa(len(b.Args())+2),
		append(b.Args(), opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []*AnnotationRow{}
	for rows.Next() {
		a, err := scanAnnotation(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from annotation where `+where, b.Args()...).Scan(&count); err != nil {
		return nil, err
	}
	page := map[string]any{"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size()}
	if search != "" {
		page["search"] = search
	}
	return page, nil
}

// CreateAnnotation mirrors annotation.create({ data }) (Prisma's @default and
// @updatedAt fill in createdAt/updatedAt).
func (s *Store) CreateAnnotation(ctx context.Context, websiteID string, userID *string, date time.Time, allDay bool, note string) (*AnnotationRow, error) {
	row := s.Pool.QueryRow(ctx, `insert into annotation (annotation_id, website_id, user_id, date, all_day, note, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, now(), now()) returning `+annotationCols,
		newUUIDString(), websiteID, userID, date, allDay, note)
	return scanAnnotation(row)
}

// UpdateAnnotation mirrors annotation.update({ where: { id }, data }).
func (s *Store) UpdateAnnotation(ctx context.Context, annotationID string, date time.Time, allDay bool, note string) (*AnnotationRow, error) {
	row := s.Pool.QueryRow(ctx, `update annotation set date = $2, all_day = $3, note = $4, updated_at = now()
		where annotation_id = $1 returning `+annotationCols, annotationID, date, allDay, note)
	return scanAnnotation(row)
}

// DeleteAnnotation mirrors annotation.delete({ where: { id } }).
func (s *Store) DeleteAnnotation(ctx context.Context, annotationID string) error {
	_, err := s.Pool.Exec(ctx, `delete from annotation where annotation_id = $1`, annotationID)
	return err
}

// SegmentRow is one stored segment; `parameters` stays a JSON object.
type SegmentRow struct {
	ID         string          `json:"id"`
	WebsiteID  string          `json:"websiteId"`
	Type       string          `json:"type"`
	Name       string          `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	CreatedAt  *models.Time    `json:"createdAt"`
	UpdatedAt  *models.Time    `json:"updatedAt"`
}

const segmentCols = `segment_id::text, website_id::text, type, name, parameters, created_at, updated_at`

func scanSegment(row interface{ Scan(...any) error }) (*SegmentRow, error) {
	var seg SegmentRow
	if err := row.Scan(&seg.ID, &seg.WebsiteID, &seg.Type, &seg.Name, &seg.Parameters, &seg.CreatedAt, &seg.UpdatedAt); err != nil {
		return nil, err
	}
	return &seg, nil
}

// GetWebsiteSegment mirrors segment.findFirst({ where: { id, websiteId } }).
func (s *Store) GetWebsiteSegment(ctx context.Context, websiteID, segmentID string) (*SegmentRow, error) {
	row := s.Pool.QueryRow(ctx, `select `+segmentCols+` from segment where segment_id = $1 and website_id = $2`, segmentID, websiteID)
	seg, err := scanSegment(row)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return seg, nil
}

// WebsiteSegments mirrors getWebsiteSegments(): pagedQuery with no orderBy, so
// the row order is whatever Postgres returns.
func (s *Store) WebsiteSegments(ctx context.Context, websiteID, segmentType string, opt ListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	where := "website_id = " + b.Add(websiteID) + " and type = " + b.Add(segmentType)
	if opt.Search != "" {
		where += " and name ilike " + b.Add("%"+escapeLike(opt.Search)+"%")
	}
	rows, err := s.Pool.Query(ctx, `select `+segmentCols+` from segment where `+where+`
		limit $`+strconv.Itoa(len(b.Args())+1)+` offset $`+strconv.Itoa(len(b.Args())+2),
		append(b.Args(), opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []*SegmentRow{}
	for rows.Next() {
		seg, err := scanSegment(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, seg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from segment where `+where, b.Args()...).Scan(&count); err != nil {
		return nil, err
	}
	page := map[string]any{"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size()}
	if opt.Search != "" {
		page["search"] = opt.Search
	}
	return page, nil
}

// CreateSegment mirrors segment.create({ data }).
func (s *Store) CreateSegment(ctx context.Context, websiteID, segmentType, name string, parameters []byte) (*SegmentRow, error) {
	row := s.Pool.QueryRow(ctx, `insert into segment (segment_id, website_id, type, name, parameters, created_at, updated_at)
		values ($1, $2, $3, $4, $5, now(), now()) returning `+segmentCols,
		newUUIDString(), websiteID, segmentType, name, parameters)
	return scanSegment(row)
}

// UpdateSegment mirrors segment.update({ where: { id }, data }).
func (s *Store) UpdateSegment(ctx context.Context, segmentID, segmentType, name string, parameters []byte) (*SegmentRow, error) {
	row := s.Pool.QueryRow(ctx, `update segment set type = $2, name = $3, parameters = $4, updated_at = now()
		where segment_id = $1 returning `+segmentCols, segmentID, segmentType, name, parameters)
	return scanSegment(row)
}

// DeleteSegment mirrors segment.delete({ where: { id } }).
func (s *Store) DeleteSegment(ctx context.Context, segmentID string) error {
	_, err := s.Pool.Exec(ctx, `delete from segment where segment_id = $1`, segmentID)
	return err
}
