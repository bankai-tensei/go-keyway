package contracttest

import "time"

// Helpers for the harnesses (one <resource>.go per resource, and specimen.go).

// fixtureText makes strings exercise quoting, escaping and multi-byte
// characters in every store.
const fixtureText = " 'quoted' \"double\" \\ % _ ,;\n日本語 ✓"

// fixtureStep is how far Mutate moves a time. It is not a whole second, so
// a store that drops sub-second precision fails the round-trip.
const fixtureStep = time.Hour + 1234*time.Microsecond

// fixtureTime is New's base time for n: normalized, with microseconds set.
func fixtureTime(n int) time.Time {
	return time.Date(2025, 3, 4, 5, 6, 7, 123456000, time.UTC).Add(time.Duration(n) * time.Hour)
}

// flipTime turns nil into a time derived from base, and non-nil into nil.
func flipTime(t *time.Time, base time.Time) *time.Time {
	return flip(t, base.Add(fixtureStep))
}

// flip turns nil into &v, and non-nil into nil (Mutate of a nullable field).
func flip[V any](p *V, v V) *V {
	if p != nil {
		return nil
	}
	return &v
}

func ptr[V any](v V) *V { return &v }
