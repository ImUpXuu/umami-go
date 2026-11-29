package queries

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FilterColumns mirrors FILTER_COLUMNS in src/lib/constants.ts:83-108.
var FilterColumns = map[string]string{
	"path": "url_path", "entry": "url_path", "exit": "url_path",
	"referrer": "referrer_domain", "domain": "referrer_domain",
	"hostname": "hostname", "distinctId": "distinct_id", "title": "page_title",
	"query": "url_query", "os": "os", "browser": "browser", "device": "device",
	"country": "country", "region": "region", "city": "city", "language": "language",
	"event": "event_name", "tag": "tag", "eventType": "event_type",
	"utmSource": "utm_source", "utmMedium": "utm_medium", "utmCampaign": "utm_campaign",
	"utmContent": "utm_content", "utmTerm": "utm_term",
}

// EventColumnNames mirrors EVENT_COLUMNS in src/lib/constants.ts:47.
var EventColumnNames = []string{
	"path", "fullPath", "entry", "exit", "referrer", "domain", "title", "query",
	"event", "tag", "hostname", "utmSource", "utmMedium", "utmCampaign",
	"utmContent", "utmTerm",
}

// SessionColumnNames mirrors SESSION_COLUMNS in src/lib/constants.ts:63.
var SessionColumnNames = []string{
	"browser", "os", "device", "screen", "language", "country", "city", "region",
	"distinctId",
}

// SessionColumns mirrors SESSION_COLUMNS: these live on the session table on
// Postgres, so any filter using them forces the inner join.
var SessionColumns = map[string]bool{
	"browser": true, "os": true, "device": true, "screen": true, "language": true,
	"country": true, "city": true, "region": true, "distinctId": true,
}

// EventColumns is the EVENT_COLUMNS membership set.
var EventColumns = map[string]bool{}

func init() {
	for _, n := range EventColumnNames {
		EventColumns[n] = true
	}
}

// joinSessionName mirrors the parseFilters scan: the literal `referrer` plus
// every SESSION_COLUMNS entry (including `screen`, which has no FILTER_COLUMNS
// mapping but still forces the join).
func joinSessionName(name string) bool {
	return name == "referrer" || SessionColumns[name]
}

// Operator codes from src/lib/constants.ts:153-170.
const (
	OpEquals        = "eq"
	OpNotEquals     = "neq"
	OpContains      = "c"
	OpNotContains   = "dnc"
	OpRegex         = "re"
	OpNotRegex      = "nre"
	OpGreaterThan   = "gt"
	OpLessThan      = "lt"
	OpGreaterEquals = "gte"
	OpLessEquals    = "lte"
	OpBefore        = "bf"
	OpAfter         = "af"
)

// Filter is one parsed `name: operator.value` filter.
type Filter struct {
	Name      string
	Column    string
	Operator  string
	Values    []string
	ParamName string
}

// Cohort is the expanded stored cohort segment of getQueryFilters().
type Cohort struct {
	StartDate time.Time
	EndDate   time.Time
	Items     []Filter
	Match     string
	Action    string
}

// Filters is the parsed filter set for one analytics query.
type Filters struct {
	WebsiteID              string
	StartDate              any
	EndDate                any
	Timezone               string
	Unit                   string
	Items                  []Filter
	Match                  string
	ExcludeBounce          bool
	EventType              *int
	Search                 string
	Compare                string
	Page                   int
	PageSize               int
	MaxResults             int
	OrderBy                string
	SortDescending         bool
	EventPropertyFilters   []PropertyFilter
	SessionPropertyFilters []PropertyFilter
	// PfFilters holds the legacy `pf_<name>` property filters, which only the
	// event-data / session-data routes parse (parsePropertyFilters).
	PfFilters []PropertyFilter
	Cohort                 *Cohort
	// Keys holds the raw query keys the reference sees in Object.keys(filters),
	// so `path` counts towards hasEventFilters while `path1` does not.
	Keys map[string]bool
}

type PropertyFilter struct {
	DataType int
	Operator string
	Name     string
	Value    string
}

// SQLBuilder accumulates positional parameters.
type SQLBuilder struct {
	args []any
}

func (b *SQLBuilder) Add(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", len(b.args))
}

func (b *SQLBuilder) Args() []any { return b.args }

// tableFor picks the joined session table for session columns, otherwise the
// event table (mirrors mapFilter's routing).
func tableFor(name string) string {
	if SessionColumns[name] {
		return "session"
	}
	return "website_event"
}

// BuildFilterQuery mirrors getFilterQuery(): equality operators become
// `= ANY(...)`, negative ones coalesce NULL to '', search operators use ILIKE and
// regex uses POSIX case-insensitive matching.
func (b *SQLBuilder) BuildFilterQuery(f *Filters) string {
	var orClauses, andClauses []string
	isOr := f.Match == "any"

	for _, item := range f.Items {
		clause := b.filterClause(item)
		if clause == "" {
			continue
		}
		if item.Name == "eventType" {
			andClauses = append(andClauses, "and "+clause)
		} else if isOr {
			orClauses = append(orClauses, clause)
		} else {
			andClauses = append(andClauses, "and "+clause)
		}
		if item.Name == "referrer" {
			andClauses = append(andClauses, "and (website_event.referrer_domain != regexp_replace(website_event.hostname, '^www.', '') or website_event.referrer_domain is null)")
		}
	}
	var parts []string
	if len(orClauses) > 0 {
		parts = append(parts, "and (\n  "+strings.Join(orClauses, "\n  or ")+"\n)")
	}
	parts = append(parts, andClauses...)
	return strings.Join(parts, "\n")
}

// filterClause mirrors mapFilter for one filter.
func (b *SQLBuilder) filterClause(item Filter) string {
	name := strings.TrimPrefix(item.Name, "cohort_")
	col := tableFor(name) + "." + item.Column
	switch item.Operator {
	case OpEquals:
		if name == "eventType" {
			n, _ := strconv.ParseInt(firstValue(item.Values), 10, 64)
			return fmt.Sprintf("%s = ANY(%s::int[])", col, b.eventTypeArg(n))
		}
		return fmt.Sprintf("%s = ANY(%s)", col, b.Add(stringSlice(item.Values)))
	case OpNotEquals:
		return fmt.Sprintf("coalesce(%s, '') != ALL(%s)", col, b.Add(stringSlice(item.Values)))
	case OpContains:
		return fmt.Sprintf("%s ilike %s", col, b.Add("%"+firstValue(item.Values)+"%"))
	case OpNotContains:
		return fmt.Sprintf("coalesce(%s, '') not ilike %s", col, b.Add("%"+firstValue(item.Values)+"%"))
	case OpRegex:
		return fmt.Sprintf("%s ~* %s", col, b.Add(firstValue(item.Values)))
	case OpNotRegex:
		return fmt.Sprintf("coalesce(%s, '') !~* %s", col, b.Add(firstValue(item.Values)))
	}
	return ""
}

// eventTypeArg binds eventType as an int array; the reference passes the raw
// query string with the column's own type, which Postgres reads as event_type
// = ANY('{2}') for the integer column.
func (b *SQLBuilder) eventTypeArg(n int64) string {
	return b.Add([]int64{n})
}

func firstValue(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// BuildCohortQuery mirrors getCohortQuery(): an inner join onto the sessions
// matching the stored cohort segment. The caller appends the `{{websiteId}}`
// parameter before this method so both placeholders resolve.
func (b *SQLBuilder) BuildCohortQuery(f *Filters) string {
	c := f.Cohort
	if c == nil {
		return ""
	}
	isOr := c.Match == "any"
	var orClauses, andClauses []string
	for _, item := range c.Items {
		clause := b.filterClause(item)
		if clause == "" {
			continue
		}
		if item.Name == c.Action {
			andClauses = append(andClauses, "and "+clause)
		} else if isOr {
			orClauses = append(orClauses, clause)
		} else {
			andClauses = append(andClauses, "and "+clause)
		}
	}
	var parts []string
	if len(orClauses) > 0 {
		parts = append(parts, "and (\n  "+strings.Join(orClauses, "\n  or ")+"\n)")
	}
	parts = append(parts, andClauses...)
	websiteArg := b.Add(f.WebsiteID)
	return `join
    (select distinct website_event.session_id
    from website_event
    join session on session.session_id = website_event.session_id
      and session.website_id = website_event.website_id
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.created_at between ` + b.Add(c.StartDate) + ` and ` + b.Add(c.EndDate) + `
      ` + strings.Join(parts, "\n") + `
    ) cohort
    on cohort.session_id = website_event.session_id
    `
}

// BuildPropertyFilterQuery mirrors parseFilters' concatenation of
// getEventPropertyFilterQuery and getSessionPropertyFilterQuery.
func (b *SQLBuilder) BuildPropertyFilterQuery(f *Filters) string {
	var parts []string
	if sql := b.propertyExists(f.EventPropertyFilters, "event", f); sql != "" {
		parts = append(parts, sql)
	}
	if sql := b.propertyExists(f.SessionPropertyFilters, "session", f); sql != "" {
		parts = append(parts, sql)
	}
	return strings.Join(parts, "\n")
}

func (b *SQLBuilder) propertyExists(filters []PropertyFilter, kind string, f *Filters) string {
	if len(filters) == 0 {
		return ""
	}
	// A filter set whose values are all empty produces no condition and
	// therefore no SQL at all. Decide that before binding anything, so no
	// placeholder is left without an argument (pgx rejects that).
	probe := &SQLBuilder{}
	anyCondition := false
	for _, p := range filters {
		if probe.propertyCondition(p, f.Timezone) != "" {
			anyCondition = true
			break
		}
	}
	if !anyCondition {
		return ""
	}
	table, column, outerColumn := "event_data", "website_event_id", "website_event.event_id"
	dateFilter := ""
	if kind == "event" {
		dateFilter = "and created_at between " + b.Add(f.StartDate) + " and " + b.Add(f.EndDate)
	} else {
		table, column, outerColumn = "session_data", "session_id", "website_event.session_id"
	}
	var clauses, keyRefs []string
	for _, p := range filters {
		// A filter whose value is empty produces no condition and is dropped
		// entirely (the reference `return`s before pushing its key), so no
		// unreferenced placeholder is bound — Postgres rejects those.
		cond := b.propertyCondition(p, f.Timezone)
		if cond == "" {
			continue
		}
		keyParam := b.Add(p.Name)
		keyRefs = append(keyRefs, keyParam)
		clauses = append(clauses, `bool_or(data_key = `+keyParam+` and data_type = `+strconv.Itoa(p.DataType)+` and `+cond+`)`)
	}
	if len(clauses) == 0 {
		return ""
	}
	websiteArg := b.Add(f.WebsiteID)
	return `and exists (
      select 1
      from ` + table + `
      where website_id = ` + websiteArg + `::uuid
        and ` + column + ` = ` + outerColumn + `
        ` + dateFilter + `
        and data_key in (` + strings.Join(keyRefs, ", ") + `)
      group by website_id, ` + column + `
      having ` + strings.Join(clauses, "\n        and ") + `
    )`
}

// propertyCondition mirrors the operator switch of getPropertyFilterQuery.
func (b *SQLBuilder) propertyCondition(p PropertyFilter, timezone string) string {
	switch p.DataType {
	case 2: // number
		col := "cast(number_value as decimal)"
		arg := b.Add(floatValue(p.Value))
		switch p.Operator {
		case OpEquals:
			return col + " = " + arg
		case OpNotEquals:
			return col + " != " + arg
		case OpGreaterThan:
			return col + " > " + arg
		case OpLessThan:
			return col + " < " + arg
		case OpGreaterEquals:
			return col + " >= " + arg
		case OpLessEquals:
			return col + " <= " + arg
		}
		return col + " = " + arg
	case 4: // date
		if p.Value == "" {
			return ""
		}
		dateCol := "(date_value at time zone 'utc')::date"
		if timezone != "" && !IsUTCTimezone(timezone) {
			dateCol = "(date_value at time zone " + b.Add(timezone) + ")::date"
		}
		arg := b.Add(p.Value)
		switch p.Operator {
		case OpBefore:
			return dateCol + " < " + arg + "::date"
		case OpAfter:
			return dateCol + " > " + arg + "::date"
		}
		return dateCol + " = " + arg + "::date"
	case 5: // array
		if p.Value == "" {
			return ""
		}
		arg := b.Add(p.Value)
		exists := `exists (
                select 1
                from jsonb_array_elements_text(coalesce(string_value, '[]')::jsonb) as array_item(value)
                where array_item.value = ` + arg + `
              )`
		if p.Operator == OpContains {
			return exists
		}
		return "not " + exists
	}
	col := "string_value"
	switch {
	case p.Operator == OpEquals || p.Operator == OpNotEquals:
		vals := splitFilterValues(p.Value)
		if len(vals) == 0 {
			return ""
		}
		arg := b.Add(vals)
		if p.Operator == OpEquals {
			return col + " = ANY(" + arg + ")"
		}
		return col + " != ALL(" + arg + ")"
	case p.Operator == OpRegex || p.Operator == OpNotRegex:
		if p.Value == "" {
			return ""
		}
		arg := b.Add(p.Value)
		if p.Operator == OpRegex {
			return col + " ~* " + arg
		}
		return col + " !~* " + arg
	}
	if p.Value == "" {
		return ""
	}
	arg := b.Add("%" + p.Value + "%")
	if p.Operator == OpContains {
		return col + " ilike " + arg
	}
	return col + " not ilike " + arg
}

func splitFilterValues(v string) []string {
	raw := strings.Split(v, ",")
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func floatValue(v string) float64 {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0
	}
	return f
}

// NeedsJoinSession mirrors the joinSession detection in parseFilters(): any
// referrer or session-column filter forces the join.
func (f *Filters) NeedsJoinSession(extra bool) bool {
	if extra {
		return true
	}
	for _, item := range f.Items {
		name := item.Name
		if strings.HasPrefix(name, "cohort_") {
			continue // cohort filters live inside their own subquery
		}
		if joinSessionName(name) {
			return true
		}
	}
	return false
}

// HasEventColumn mirrors `EVENT_COLUMNS.some(item => Object.keys(filters).includes(item))`:
// the check is on the raw query keys, not on the parsed filter names.
func (f *Filters) HasEventColumn() bool {
	for name := range f.Keys {
		if EventColumns[name] {
			return true
		}
	}
	return false
}

// DateQuery mirrors getDateQuery().
func (b *SQLBuilder) DateQuery(f *Filters) string {
	if f.StartDate == nil {
		return ""
	}
	if f.EndDate == nil {
		return "and website_event.created_at >= " + b.Add(f.StartDate)
	}
	return "and website_event.created_at between " + b.Add(f.StartDate) + " and " + b.Add(f.EndDate)
}

func stringSlice(v []string) any { return v }
