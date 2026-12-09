package domain

import "time"

// TimePrecision is the precision of every stored time: Postgres timestamptz
// keeps microseconds, and DynamoDB stores times as fixed-width strings with
// six fractional digits.
const TimePrecision = time.Microsecond

// MinTimeYear and MaxTimeYear bound the UTC year of every time the
// application accepts and stores. RFC 3339 (the JSON encoding of a
// date-time) and the DynamoDB encoding have four-digit years, so a time
// outside these years could be stored but never returned. An input such
// as "9999-12-31T23:59:59-23:59" is valid RFC 3339 and is year 10000 in
// UTC: services reject it with CheckTime.
const (
	MinTimeYear = 1
	MaxTimeYear = 9999
)

// NormalizeTime returns t in UTC, truncated to TimePrecision. The service
// layer normalizes every time before handing an entity to a repository, so
// all stores hold (and return) the same instant.
func NormalizeTime(t time.Time) time.Time {
	return t.UTC().Truncate(TimePrecision)
}

// NormalizeTimePtr is NormalizeTime for nullable fields; nil stays nil.
func NormalizeTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	n := NormalizeTime(*t)
	return &n
}

// IsNormalizedTime reports whether t is in UTC and has no precision finer
// than TimePrecision, i.e. whether NormalizeTime would leave it unchanged.
func IsNormalizedTime(t time.Time) bool {
	return t.Location() == time.UTC && t.Nanosecond()%int(TimePrecision) == 0
}

// TimeInRange reports whether t's UTC year is within MinTimeYear..MaxTimeYear.
func TimeInRange(t time.Time) bool {
	y := t.UTC().Year()
	return y >= MinTimeYear && y <= MaxTimeYear
}

// timeRangeMessage is the client-facing explanation of TimeInRange.
const timeRangeMessage = "must be between 0001-01-01T00:00:00Z and 9999-12-31T23:59:59Z (in UTC)"

// CheckTime returns one FieldError for field when t is outside the
// accepted range (TimeInRange), and nil otherwise. Services call it for
// every client-supplied time before storing it:
//
//	errs = append(errs, domain.CheckTime("/due_at", in.DueAt)...)
func CheckTime(field string, t time.Time) []FieldError {
	if TimeInRange(t) {
		return nil
	}
	return []FieldError{{Field: field, Message: timeRangeMessage}}
}

// CheckTimePtr is CheckTime for nullable fields; nil is always valid.
func CheckTimePtr(field string, t *time.Time) []FieldError {
	if t == nil {
		return nil
	}
	return CheckTime(field, *t)
}
