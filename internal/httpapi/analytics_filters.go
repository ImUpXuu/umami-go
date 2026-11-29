package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/umami-go/umami/internal/queries"
)

// Analytics request handling, ported from
//   src/lib/schema.ts       withDateRange / withPeriodDateRange / filterParams
//   src/lib/request.ts      parseRequest, resolvePeriodDateRange, getRequestDateRange,
//                           getRequestFilters, getQueryFilters, setWebsiteDate
//   src/lib/params.ts       parseFilterValue, filtersObjectToArray,
//                           parseUniversalEventPropertyFilters, parseSessionPropertyFilters
//
// The reference validates the whole query object first (zod collects every field
// error, and its superRefine only runs when the object parsed), then hands the
// parsed values to getQueryFilters. Both steps are reproduced here: validate*
// fills one error tree per request, buildFilters resolves dates, timezone, unit,
// filters and the segment/cohort expansion.

type analyticsMode int

const (
	// modeDateRange is withDateRange(): startAt/endAt (floats allowed),
	// startDate/endDate (ISO), timezone, unit, compare, period.
	modeDateRange analyticsMode = iota
	// modePeriod is withPeriodDateRange(): optional int startAt/endAt plus period.
	modePeriod
	// modeRealtime is the /api/realtime schema: timezone, unit, filter params.
	modeRealtime
	// modeAnalytics is src/lib/analytics-schema.ts analyticsSchema(): required
	// int startAt/endAt in [0, 8.64e15], timezone, unit, filterParams and the
	// `endAt >= startAt` refine. No period/compare/startDate/endDate.
	modeAnalytics
)

// analyticsQueryOpts lists the extra fields an endpoint declares beyond the
// shared date/filter parameters.
type analyticsQueryOpts struct {
	Mode            analyticsMode
	Required        bool // withDateRange(required) / withPeriodDateRange(required)
	RequireTimezone bool
	TypeEnum        []string // required enum `type` (values)
	NeedType        bool     // required plain string `type` (metrics)
	NeedLimit       bool     // limit + offset
	NeedSearch      bool
	NeedPaging      bool
	NeedDistinctID  bool // activity: distinctId, max 50
	NeedTimezone    bool // date-range endpoints that do not accept a timezone
	NoTimezone      bool
	// NoFilterParams drops the filterParams half for routes whose schema does
	// not declare it (values / export / annotations): those keys are stripped by
	// zod and never validated.
	NoFilterParams bool
	// ExtraString declares one plain `z.string()` param under this name (the
	// event-data routes use `event` / `eventName`).
	ExtraString string
	// ExtraOptional is the same but optional.
	ExtraOptional string
	// NeedPropertyName declares a required `propertyName` string.
	NeedPropertyName bool
	// NeedDataType declares an optional `dataType` coerced int.
	NeedDataType bool
	// NeedMetric declares `metric` (sum|avg|count, default sum) for the numeric
	// series endpoints.
	NeedMetric bool
	// NeedSortRefine adds analyticsSchema's `endAt >= startAt` refinement, which
	// the report routes (savedStats / funnel / goal) inherit.
	NeedSortRefine bool
	// NeedMetricEnum declares an optional `metric` enum (performance routes) and
	// stores it in MetricNamed.
	NeedMetricEnum bool
	MetricChoices  []string
	// NeedPerfType declares the required /performance/metrics `type` enum.
	NeedPerfType bool
	// NeedBoundedLimit declares the 1..500 `limit` of /performance/metrics.
	NeedBoundedLimit bool
	// NeedReplayParams declares replayParams (`minDuration`, a non-negative int
	// in seconds) — only the replays list endpoint uses it.
	NeedReplayParams bool
}

// analyticsParams holds the validated query values.
type analyticsParams struct {
	startAt, endAt     *float64
	startDate, endDate *string
	Timezone           string
	Period             string
	Unit               string
	Compare            string
	Type               string
	Limit              *float64
	Offset             *float64
	Search             string
	Page               int
	PageSize           int
	MaxResults         int
	DistinctID         string
	Extra              string
	PropertyName       string
	DataType           *int
	Metric             string
	MetricNamed        string
	PerfType           string
	BoundedLimit       *int
	MinDuration        *int64
}

// coerceNumber mirrors z.coerce.number() over a query string.
func coerceNumber(t errorTree, q url.Values, key string) (*float64, bool) {
	vs, present := q[key]
	if !present || len(vs) == 0 {
		return nil, false
	}
	f, bad := jsNumber(vs[len(vs)-1])
	if bad != "" {
		t.child(key).Add("Invalid input: expected number, received " + bad)
		return nil, false
	}
	return &f, true
}

// coerceIntParam mirrors z.coerce.number().int() over a query string.
func coerceIntParam(t errorTree, q url.Values, key string) (*int64, bool) {
	vs, present := q[key]
	if !present || len(vs) == 0 {
		return nil, false
	}
	f, bad := jsNumber(vs[len(vs)-1])
	if bad != "" {
		t.child(key).Add("Invalid input: expected number, received " + bad)
		return nil, false
	}
	if f != math.Trunc(f) {
		t.child(key).Add("Invalid input: expected int, received number")
		return nil, false
	}
	// z.int() enforces Number.MAX_SAFE_INTEGER.
	if f > 9007199254740991 {
		t.child(key).Add("Too big: expected int to be <=9007199254740991")
		return nil, false
	}
	if f < -9007199254740991 {
		t.child(key).Add("Too small: expected int to be >=-9007199254740991")
		return nil, false
	}
	v := int64(f)
	return &v, true
}

// coerceBoundedInt mirrors z.coerce.number().int().min(0).max(8640000000000000).
func coerceBoundedInt(t errorTree, q url.Values, key string) (*int64, bool) {
	v, ok := coerceIntParam(t, q, key)
	if !ok || v == nil {
		return nil, false
	}
	if *v < 0 {
		t.child(key).Add("Too small: expected number to be >=0")
		return nil, false
	}
	if *v > 8640000000000000 {
		t.child(key).Add("Too big: expected number to be <=8640000000000000")
		return nil, false
	}
	return v, true
}

// positiveInt mirrors z.coerce.number().int().positive().optional().
func positiveInt(t errorTree, q url.Values, key string) int {
	v, ok := coerceIntParam(t, q, key)
	if !ok || v == nil {
		return 0
	}
	if *v <= 0 {
		t.child(key).Add("Too small: expected number to be >0")
		return 0
	}
	return int(*v)
}

// validateTimezone mirrors timezoneParam (Intl validation + normalization).
func validateTimezone(t errorTree, q url.Values, key string, required bool) string {
	vs, present := q[key]
	if !present || len(vs) == 0 {
		if required {
			t.child(key).Add("Invalid input: expected string, received undefined")
		}
		return ""
	}
	v := vs[len(vs)-1]
	if !queries.IsValidTimezone(v) {
		t.child(key).Add("Invalid timezone")
		return ""
	}
	return queries.NormalizeTimezone(v)
}

// validateUnit mirrors unitParam.
func validateUnit(t errorTree, q url.Values, key string) string {
	v, present := firstValueOf(q, key)
	if !present {
		return ""
	}
	for _, u := range []string{"year", "month", "hour", "day", "minute"} {
		if v == u {
			return v
		}
	}
	t.child(key).Add("Invalid unit")
	return ""
}

// datePeriods mirrors DATE_PERIODS in src/lib/date.ts:56.
var datePeriods = []string{
	"today", "24h", "7d", "30d", "0day", "24hour", "0week", "7day", "0month",
	"30day", "90day", "0year", "6month", "12month",
}

// validateFilterParams mirrors the filterParams half of every analytics schema.
func validateFilterParams(t errorTree, q url.Values) {
	for _, key := range []string{"segment", "cohort"} {
		if v, present := firstValueOf(q, key); present {
			if !isZodUUIDString(v) {
				t.child(key).Add("Invalid UUID")
			}
		}
	}
	if _, present := q["eventType"]; present {
		if v, ok := coerceIntParam(t, q, "eventType"); ok && v != nil && *v <= 0 {
			t.child("eventType").Add("Too small: expected number to be >0")
		}
	}
	optionalEnum(t, q, "match", []string{"all", "any"})
}

// validateAnalyticsQuery runs the endpoint's schema over the query string.
func validateAnalyticsQuery(q url.Values, opts analyticsQueryOpts) (*analyticsParams, errorTree) {
	t := newErrorTree()
	p := &analyticsParams{}

	if opts.Mode == modeDateRange {
		// withDateRange always carries timezone/unit/compare.
		p.Timezone = validateTimezone(t, q, "timezone", false)
	}
	switch opts.Mode {
	case modeDateRange:
		startAt, okStart := coerceNumber(t, q, "startAt")
		endAt, okEnd := coerceNumber(t, q, "endAt")
		p.startAt, p.endAt = startAt, endAt
		if v, present := firstValueOf(q, "startDate"); present {
			if !isJSDateString(v) {
				t.child("startDate").Add("Invalid input: expected date, received Date")
			} else {
				p.startDate = &v
			}
		}
		if v, present := firstValueOf(q, "endDate"); present {
			if !isJSDateString(v) {
				t.child("endDate").Add("Invalid input: expected date, received Date")
			} else {
				p.endDate = &v
			}
		}
		p.Unit = validateUnit(t, q, "unit")
		p.Compare = optionalEnum(t, q, "compare", []string{"prev", "yoy"})
		p.Period = optionalEnum(t, q, "period", datePeriods)
		if !opts.NoFilterParams {
			validateFilterParams(t, q)
		}
		if t.Empty() {
			hasTimestamps := startAt != nil && endAt != nil
			hasDates := p.startDate != nil && p.endDate != nil
			hasExplicitRange := startAt != nil || endAt != nil || p.startDate != nil || p.endDate != nil
			hasPeriod := p.Period != ""
			_ = okStart
			_ = okEnd
			if opts.Required && !hasTimestamps && !hasDates && !hasPeriod {
				t.ErrTree.Add("Either startAt+endAt, startDate+endDate, or period must be provided")
			}
			if hasPeriod && hasExplicitRange {
				t.ErrTree.Add("period cannot be combined with an explicit date range")
			}
			if !opts.Required && !hasTimestamps && !hasDates && !hasPeriod && hasExplicitRange {
				// Annotation lists accept a partial range; the reference's
				// withPeriodDateRange(false) reports the pairing instead.
				_ = hasExplicitRange
			}
		}

	case modePeriod:
		startAt, okStart := coerceIntParam(t, q, "startAt")
		endAt, okEnd := coerceIntParam(t, q, "endAt")
		if startAt != nil {
			f := float64(*startAt)
			p.startAt = &f
		}
		if endAt != nil {
			f := float64(*endAt)
			p.endAt = &f
		}
		p.Period = optionalEnum(t, q, "period", datePeriods)
		if opts.RequireTimezone {
			p.Timezone = validateTimezone(t, q, "timezone", true)
		}
		p.Unit = validateUnit(t, q, "unit")
		if !opts.NoFilterParams {
			validateFilterParams(t, q)
		}
		if t.Empty() {
			hasStartAt := okStart && startAt != nil
			hasEndAt := okEnd && endAt != nil
			hasPeriod := p.Period != ""
			if hasStartAt != hasEndAt {
				t.ErrTree.Add("startAt and endAt must be provided together")
			}
			if opts.Required && !hasStartAt && !hasPeriod {
				t.ErrTree.Add("Either startAt+endAt or period must be provided")
			}
			if hasPeriod && (hasStartAt || hasEndAt) {
				t.ErrTree.Add("period cannot be combined with an explicit date range")
			}
		}

	case modeAnalytics:
		p.Timezone = validateTimezone(t, q, "timezone", false)
		startAt, okStart := coerceBoundedInt(t, q, "startAt")
		endAt, okEnd := coerceBoundedInt(t, q, "endAt")
		if startAt == nil {
			t.child("startAt").Add("Invalid input: expected number, received undefined")
		}
		if endAt == nil {
			t.child("endAt").Add("Invalid input: expected number, received undefined")
		}
		if okStart && okEnd && startAt != nil && endAt != nil {
			sf, ef := float64(*startAt), float64(*endAt)
			p.startAt, p.endAt = &sf, &ef
		}
		p.Unit = validateUnit(t, q, "unit")
		if !opts.NoFilterParams {
			validateFilterParams(t, q)
		}
		if t.Empty() {
			if p.startAt != nil && p.endAt != nil {
				if *p.endAt < *p.startAt {
					t.child("endAt").Add("endAt must be greater than or equal to startAt")
				}
			} else {
				t.child("endAt").Add("endAt must be greater than or equal to startAt")
			}
		}

	case modeRealtime:
		p.Timezone = validateTimezone(t, q, "timezone", false)
		p.Unit = validateUnit(t, q, "unit")
		validateFilterParams(t, q)
	}

	if opts.NeedType {
		if v, present := firstValueOf(q, "type"); !present {
			t.child("type").Add("Invalid input: expected string, received undefined")
		} else {
			p.Type = v
		}
	}
	if opts.TypeEnum != nil {
		if _, present := firstValueOf(q, "type"); !present {
			t.child("type").Add("Invalid option: expected one of " + quotedChoices(opts.TypeEnum))
		} else {
			p.Type = optionalEnum(t, q, "type", opts.TypeEnum)
		}
	}
	if opts.NeedLimit {
		if v, ok := coerceNumber(t, q, "limit"); ok {
			p.Limit = v
		}
		if v, ok := coerceNumber(t, q, "offset"); ok {
			p.Offset = v
		}
	}
	if opts.NeedSearch {
		p.Search = optionalString(t, q, "search", 0)
	}
	if opts.NeedPaging {
		p.Page = positiveInt(t, q, "page")
		p.PageSize = positiveInt(t, q, "pageSize")
		p.MaxResults = positiveInt(t, q, "maxResults")
	}
	if opts.NeedDistinctID {
		p.DistinctID = optionalString(t, q, "distinctId", 50)
	}
	if opts.ExtraString != "" {
		if v, present := firstValueOf(q, opts.ExtraString); !present {
			t.child(opts.ExtraString).Add("Invalid input: expected string, received undefined")
		} else {
			p.Extra = v
		}
	}
	if opts.ExtraOptional != "" {
		p.Extra = optionalString(t, q, opts.ExtraOptional, 0)
	}
	if opts.NeedPropertyName {
		if v, present := firstValueOf(q, "propertyName"); !present {
			t.child("propertyName").Add("Invalid input: expected string, received undefined")
		} else {
			p.PropertyName = v
		}
	}
	if opts.NeedDataType {
		if v, ok := coerceIntParam(t, q, "dataType"); ok && v != nil {
			n := int(*v)
			p.DataType = &n
		}
	}
	if opts.NeedMetric {
		p.Metric = optionalEnum(t, q, "metric", []string{"sum", "avg", "count"})
		if p.Metric == "" {
			p.Metric = "sum"
		}
	}
	if opts.NeedMetricEnum {
		p.MetricNamed = optionalEnum(t, q, "metric", opts.MetricChoices)
	}
	if opts.NeedPerfType {
		p.PerfType = requiredEnumQuery(t, q, "type", []string{"path", "title", "device", "browser"})
	}
	if opts.NeedBoundedLimit {
		if v, ok := coerceIntParam(t, q, "limit"); ok && v != nil {
			if *v < 1 {
				t.child("limit").Add("Too small: expected number to be >=1")
			} else if *v > 500 {
				t.child("limit").Add("Too big: expected number to be <=500")
			} else {
				n := int(*v)
				p.BoundedLimit = &n
			}
		}
	}
	if opts.NeedSortRefine && t.Empty() && p.startAt != nil && p.endAt != nil &&
		*p.endAt < *p.startAt {
		t.child("endAt").Add("endAt must be greater than or equal to startAt")
	}
	if opts.NeedReplayParams {
		if v, present := firstValueOf(q, "minDuration"); present {
			f, bad := jsNumber(v)
			if bad != "" {
				t.child("minDuration").Add("Invalid input: expected number, received " + bad)
			} else if f != math.Trunc(f) {
				t.child("minDuration").Add("Invalid input: expected int, received number")
			} else if f < 0 {
				t.child("minDuration").Add("Too small: expected number to be >=0")
			} else {
				n := int64(f)
				p.MinDuration = &n
			}
		}
	}
	return p, t
}

// errInvalidDate marks the reference's Invalid Date path (a range without
// startAt/endAt), which Prisma surfaces as a 500.
var errInvalidDate = errText("invalid date range")

// errRetiredCohort mirrors the reference's uncaught Error for a cohort whose
// action is neither path nor event (HTTP 500).
var errRetiredCohort = errText("This cohort uses a retired action and must be updated.")

type errText string

func (e errText) Error() string { return string(e) }

// buildFilters ports getQueryFilters(params, websiteId).
func (s *Server) buildFilters(ctx context.Context, p *analyticsParams, q url.Values, websiteID string) (queries.Filters, error) {
	f := queries.Filters{
		Timezone: p.Timezone, Compare: p.Compare, Search: p.Search,
		Page: p.Page, PageSize: p.PageSize, MaxResults: p.MaxResults, WebsiteID: websiteID,
	}

	now := timeNow()
	var start, end time.Time
	if p.Period != "" {
		tz := p.Timezone
		if tz == "" {
			tz = "UTC"
		}
		f.Timezone = tz
		st, en, ok := queries.PeriodRange(p.Period, tz, now)
		if !ok {
			return f, errInvalidDate
		}
		start, end = st, en
	} else if p.startAt != nil && p.endAt != nil {
		start = timeUnixMilli(int64(*p.startAt))
		end = timeUnixMilli(int64(*p.endAt))
	} else {
		// startDate/endDate parse fine but getRequestDateRange still reads
		// +startAt === NaN, and Prisma rejects the bound date.
		return f, errInvalidDate
	}

	if websiteID != "" {
		if website, err := s.Store.GetWebsite(ctx, websiteID); err == nil && website != nil {
			if website.ResetAt != nil && website.ResetAt.T.After(start) {
				start = website.ResetAt.T
			}
		}
	}

	if p.Unit != "" {
		allowed := false
		for _, u := range queries.AllowedUnits(start, end) {
			if u == p.Unit {
				allowed = true
				break
			}
		}
		if allowed {
			f.Unit = p.Unit
		} else {
			f.Unit = queries.MinimumUnit(start, end, false)
		}
	} else {
		f.Unit = queries.MinimumUnit(start, end, false)
	}
	f.StartDate = start
	f.EndDate = end

	f.Keys = make(map[string]bool, len(q))
	for key := range q {
		f.Keys[key] = true
	}

	f.Items = parseFilterItems(q)
	f.EventPropertyFilters = parseUniversalPropertyFilters(q, "epf")
	f.SessionPropertyFilters = parseSessionPropertyFilters(q)
	if v, present := firstValueOf(q, "match"); present {
		f.Match = v
	}

	if websiteID != "" {
		if seg, ok := firstValueOf(q, "segment"); ok {
			if err := s.applySegment(ctx, &f, websiteID, seg, false); err != nil {
				return f, err
			}
		}
		if coh, ok := firstValueOf(q, "cohort"); ok {
			if err := s.applySegment(ctx, &f, websiteID, coh, true); err != nil {
				return f, err
			}
		}
	}

	if v, present := firstValueOf(q, "excludeBounce"); present && v != "" {
		f.ExcludeBounce = true
	}
	if v, present := firstValueOf(q, "eventType"); present {
		if n, err := strconv.Atoi(v); err == nil {
			f.EventType = &n
		}
	}
	return f, nil
}

func firstValueOf(q url.Values, key string) (string, bool) {
	vs, ok := q[key]
	if !ok || len(vs) == 0 {
		return "", false
	}
	return vs[len(vs)-1], true
}

// segmentParams is the stored `parameters` JSON (segmentParamSchema).
type segmentParams struct {
	Filters                []segmentFilter         `json:"filters"`
	SessionPropertyFilters []segmentPropertyFilter `json:"sessionPropertyFilters"`
	Match                  string                  `json:"match"`
	DateRange              string                  `json:"dateRange"`
	Action                 *segmentAction          `json:"action"`
}

type segmentFilter struct {
	Name     string `json:"name"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

type segmentPropertyFilter struct {
	PropertyName string `json:"propertyName"`
	DataType     int    `json:"dataType"`
	Operator     string `json:"operator"`
	Value        string `json:"value"`
}

type segmentAction struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (f segmentFilter) values() []string {
	if f.Operator == queries.OpEquals || f.Operator == queries.OpNotEquals {
		return strings.Split(f.Value, ",")
	}
	return []string{f.Value}
}

// applySegment ports the `segment` / `cohort` branches of getQueryFilters.
func (s *Server) applySegment(ctx context.Context, f *queries.Filters, websiteID, segmentID string, cohort bool) error {
	seg, err := s.Store.GetWebsiteSegment(ctx, websiteID, segmentID)
	if err != nil {
		return err
	}
	if seg == nil {
		return nil
	}
	var params segmentParams
	var raw map[string]any
	if err := json.Unmarshal(seg.Parameters, &params); err != nil {
		return err
	}
	if err := json.Unmarshal(seg.Parameters, &raw); err != nil {
		return err
	}
	if !cohort {
		merged := filtersArrayToObject(params.Filters)
		f.Items = mergeFilterItems(f.Items, parseFilterItemsFromMap(merged))
		// getQueryFilters does `Object.assign(filters, ...)` with the segment's
		// filters, so their keys join Object.keys(filters) — which is what
		// getWebsiteStats' hasEventFilters (and getEventStats' branch) look at.
		if f.Keys == nil {
			f.Keys = map[string]bool{}
		}
		for key := range merged {
			f.Keys[stripTrailingDigits(key)] = true
		}
		for _, pf := range params.SessionPropertyFilters {
			f.SessionPropertyFilters = append(f.SessionPropertyFilters, queries.PropertyFilter{
				DataType: pf.DataType, Operator: pf.Operator, Name: pf.PropertyName, Value: pf.Value,
			})
		}
		if params.Match != "" {
			f.Match = params.Match
		}
		return nil
	}
	cohortStart, cohortEnd, ok := queries.ParseDateRange(params.DateRange)
	if !ok {
		return errInvalidDate
	}
	if params.Action == nil || (params.Action.Type != "path" && params.Action.Type != "event") {
		return errRetiredCohort
	}
	items := make([]queries.Filter, 0, len(params.Filters)+1)
	for _, item := range params.Filters {
		column, known := queries.FilterColumns[item.Name]
		if !known {
			continue
		}
		items = append(items, queries.Filter{
			Name: "cohort_" + item.Name, Column: column, Operator: item.Operator,
			Values: item.values(), ParamName: "cohort_" + item.Name,
		})
	}
	column := "url_path"
	if params.Action.Type == "event" {
		column = "event_name"
	}
	actionName := "cohort_" + params.Action.Type
	items = append(items, queries.Filter{Name: actionName, Column: column, Operator: queries.OpEquals,
		Values: []string{params.Action.Value}, ParamName: actionName})
	f.Cohort = &queries.Cohort{StartDate: cohortStart, EndDate: cohortEnd, Items: items,
		Match: params.Match, Action: actionName}
	return nil
}

// mergeFilterItems mirrors Object.assign: segment filters override request
// filters that share a param name.
func mergeFilterItems(base, segment []queries.Filter) []queries.Filter {
	out := append([]queries.Filter{}, base...)
	for _, s := range segment {
		replaced := false
		for i := range out {
			if out[i].ParamName == s.ParamName {
				out[i] = s
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, s)
		}
	}
	return out
}

// parseFilterItems mirrors getRequestFilters + filtersObjectToArray over the
// query string: keys whose trailing digits are stripped name a filter column.
func parseFilterItems(q url.Values) []queries.Filter {
	items := []queries.Filter{}
	for key, vals := range q {
		if len(vals) == 0 || isPropertyKey(key) {
			continue
		}
		base := stripTrailingDigits(key)
		column, known := queries.FilterColumns[base]
		// Only the keys filterParams declares survive zod's object strip, so
		// `domain`/`entry`/`exit`/`fullPath` never reach getRequestFilters.
		if !known || !isDeclaredFilterParam(base) {
			continue
		}
		op, value := splitFilterValue(vals[len(vals)-1])
		values := []string{value}
		if op == queries.OpEquals || op == queries.OpNotEquals {
			values = strings.Split(value, ",")
		}
		items = append(items, queries.Filter{Name: base, Column: column, Operator: op, Values: values, ParamName: key})
	}
	return items
}

// declaredFilterParams mirrors filterParams in src/lib/schema.ts.
var declaredFilterParams = map[string]bool{}

func init() {
	for _, k := range []string{
		"path", "referrer", "title", "query", "os", "browser", "device", "country",
		"region", "city", "tag", "hostname", "distinctId", "language", "event",
		"utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm",
		// filterParams also declares eventType, and FILTER_COLUMNS maps it, so
		// getRequestFilters keeps it like any other filter key.
		"eventType",
	} {
		declaredFilterParams[k] = true
	}
}

func isDeclaredFilterParam(name string) bool { return declaredFilterParams[name] }

func isPropertyKey(key string) bool {
	return strings.HasPrefix(key, "pf_")
}

func stripTrailingDigits(key string) string {
	i := len(key)
	for i > 0 && key[i-1] >= '0' && key[i-1] <= '9' {
		i--
	}
	return key[:i]
}

// parseFilterItemsFromMap mirrors filtersObjectToArray over a `name → "op.value"`
// map; paramName is only kept for suffixed keys.
func parseFilterItemsFromMap(m map[string]string) []queries.Filter {
	items := []queries.Filter{}
	for key, raw := range m {
		base := stripTrailingDigits(key)
		column, known := queries.FilterColumns[base]
		if !known {
			continue
		}
		op, value := splitFilterValue(raw)
		values := []string{value}
		if op == queries.OpEquals || op == queries.OpNotEquals {
			values = strings.Split(value, ",")
		}
		paramName := ""
		if key != base {
			paramName = key
		}
		items = append(items, queries.Filter{Name: base, Column: column, Operator: op, Values: values, ParamName: paramName})
	}
	return items
}

// filtersArrayToObject mirrors params.filtersArrayToObject.
func filtersArrayToObject(items []segmentFilter) map[string]string {
	counts := map[string]int{}
	out := map[string]string{}
	for _, item := range items {
		n := counts[item.Name]
		key := item.Name
		if n > 0 {
			key = item.Name + strconv.Itoa(n)
		}
		counts[item.Name] = n + 1
		out[key] = item.Operator + "." + item.Value
	}
	return out
}

var operatorCodes = map[string]bool{
	"eq": true, "neq": true, "s": true, "ns": true, "c": true, "dnc": true, "re": true,
	"nre": true, "t": true, "f": true, "gt": true, "lt": true, "gte": true, "lte": true,
	"bf": true, "af": true,
}

// splitFilterValue mirrors parseFilterValue for a raw filter string.
func splitFilterValue(v string) (op, value string) {
	dot := strings.IndexByte(v, '.')
	if dot <= 0 {
		return queries.OpEquals, v
	}
	candidate := v[:dot]
	if !operatorCodes[candidate] {
		return queries.OpEquals, v
	}
	return candidate, v[dot+1:]
}

// parseUniversalPropertyFilters mirrors parseUniversalEventPropertyFilters:
// `epfN = dataType.operator.propertyName(percent-encoded).value`.
func parseUniversalPropertyFilters(q url.Values, prefix string) []queries.PropertyFilter {
	out := []queries.PropertyFilter{}
	for key, vals := range q {
		if !hasPrefixWithIndex(key, prefix) || len(vals) == 0 {
			continue
		}
		if pf, ok := splitPropertyValue(vals[len(vals)-1], true); ok {
			out = append(out, pf)
		}
	}
	return out
}

// parseSessionPropertyFilters mirrors parseSessionPropertyFilters (spfN).
func parseSessionPropertyFilters(q url.Values) []queries.PropertyFilter {
	out := []queries.PropertyFilter{}
	for key, vals := range q {
		if !hasPrefixWithIndex(key, "spf") || len(vals) == 0 {
			continue
		}
		if pf, ok := splitPropertyValue(vals[len(vals)-1], true); ok {
			out = append(out, pf)
		}
	}
	return out
}

func hasPrefixWithIndex(key, prefix string) bool {
	if !strings.HasPrefix(key, prefix) || len(key) == len(prefix) {
		return false
	}
	for i := len(prefix); i < len(key); i++ {
		if key[i] < '0' || key[i] > '9' {
			return false
		}
	}
	return true
}

// splitPropertyValue parses `dataType.operator.name.value`.
func splitPropertyValue(v string, decodeName bool) (queries.PropertyFilter, bool) {
	parts := strings.SplitN(v, ".", 4)
	if len(parts) != 4 {
		return queries.PropertyFilter{}, false
	}
	dataType, err := strconv.Atoi(parts[0])
	if err != nil || dataType < 1 || dataType > 5 {
		return queries.PropertyFilter{}, false
	}
	if !operatorCodes[parts[1]] || parts[2] == "" {
		return queries.PropertyFilter{}, false
	}
	name := parts[2]
	if decodeName {
		name = decodeURIComponentSafe(name)
	}
	return queries.PropertyFilter{DataType: dataType, Operator: parts[1], Name: name, Value: parts[3]}, true
}

// timeNow / timeUnixMilli are indirections so tests can pin the clock.
var timeNow = func() time.Time { return time.Now() }

func timeUnixMilli(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
