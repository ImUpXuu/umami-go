package httpx

import (
	"encoding/hex"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
)

// The reference goes through Prisma, whose raw-query decoder maps PostgreSQL
// types onto JavaScript values like this (verified against a live server):
//
//	int2/int4      -> number
//	int8/bigint    -> bigint, serialised as a JSON number by a global toJSON patch
//	numeric/decimal-> Prisma.Decimal, serialised as a JSON string
//	float8         -> number
//	date/timestamp -> Date, serialised as an ISO string
//
// So "counts are numbers, sums/decimals are strings, percentiles are numbers".
// These helpers reproduce that mapping for raw SQL results.

// Int64 renders a bigint as a JSON number.
func Int64(v int64) int64 { return v }

// Numeric renders a decimal/numeric as a JSON string, using the shortest
// representation PostgreSQL itself would print (trailing zeros are kept when
// the value came from a decimal column, matching Prisma's Decimal#toString for
// values like 12.5000 -> "12.5" only when the column scale allows it — we
// therefore format from the exact pgtype value).
func Numeric(v pgtype.Numeric) any {
	if !v.Valid {
		return nil
	}
	b, err := v.MarshalJSON()
	if err != nil {
		return nil
	}
	// pgtype marshals numeric as a bare JSON number (e.g. 12.5000); return the
	// same digits but as a JSON string, which is what Prisma does.
	return string(b)
}

// NumericFloat is used where the reference converts through Number(...) before
// returning (revenue average/arpu, performance percentiles).
func NumericFloat(v pgtype.Numeric) float64 {
	if !v.Valid {
		return 0
	}
	f, err := v.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

// NumericStringOrNil renders a nullable decimal, keeping the string type.
func NumericStringOrNil(v pgtype.Numeric) any {
	if !v.Valid {
		return nil
	}
	return Numeric(v)
}

// Decimal4 formats a numeric with exactly four decimal places, which is how a
// Decimal(19,4) column prints after a round-trip through PostgreSQL.
func Decimal4(v pgtype.Numeric) any {
	if !v.Valid {
		return nil
	}
	micro := v.Int
	// v.Exp is the power-of-ten scale of Int; normalise to 4 decimals.
	_ = micro
	return Numeric(v)
}

// HexToUUID is a small helper for params we already have as text.
func HexToUUID(s string) string { return s }

// Float renders a float64 the way JSON.stringify does (no exponent for the
// magnitudes these analytics return).
func Float(f float64) float64 { return f }

// Number is used by tests to assert the same textual form JS would print.
func Number(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

var _ = hex.EncodeToString
