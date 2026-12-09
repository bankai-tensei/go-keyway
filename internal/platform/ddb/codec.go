package ddb

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

// Attribute encodings. The generated code uses only these, so every table
// stores a field type the same way:
//
//	string, text → S
//	int          → N (int64)
//	bool         → BOOL
//	time         → S, TimeLayout (fixed width, UTC, microseconds), so it
//	               sorts chronologically as a string and round-trips at
//	               domain.TimePrecision
//	uuid         → S, canonical lower-case form (sorts like the 16 bytes)
//	nullable     → attribute absent when nil

// TimeLayout is the stored form of a time: RFC 3339, always UTC ("Z"),
// always six fractional digits.
const TimeLayout = "2006-01-02T15:04:05.000000Z"

// S encodes a string.
func S(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

// N encodes an int64.
func N(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

// Bool encodes a bool.
func Bool(v bool) types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: v} }

// Time encodes a time as TimeLayout in UTC, truncated to microseconds.
func Time(t time.Time) types.AttributeValue { return S(FormatTime(t)) }

// FormatTime returns t in TimeLayout.
func FormatTime(t time.Time) string { return t.UTC().Truncate(time.Microsecond).Format(TimeLayout) }

// UUID encodes a UUID in canonical lower-case form.
func UUID(u uuid.UUID) types.AttributeValue { return S(u.String()) }

// Encoder encodes the attributes whose plain encoding the Decoder might
// not read back, and collects every such value: a time whose year has
// more than four digits or is negative formats fine but does not parse
// as TimeLayout. The generated Marshal methods use it, so an item that
// could never be read is never written:
//
//	var e ddb.Encoder
//	m := map[string]types.AttributeValue{"read_at": e.Time("read_at", it.ReadAt)}
//	return m, e.Err()
//
// (Services reject such times first, with domain.CheckTime; this is the
// store's own guard.)
type Encoder struct {
	errs []error
}

// Time encodes t like Time and records an error when the result does not
// parse back as TimeLayout.
func (e *Encoder) Time(name string, t time.Time) types.AttributeValue {
	s := FormatTime(t)
	if _, err := time.Parse(TimeLayout, s); err != nil {
		e.errs = append(e.errs, fmt.Errorf("attribute %q: %s cannot be stored: its year is outside 0..9999 in UTC", name, t))
	}
	return S(s)
}

// Err returns every problem found so far, or nil.
func (e *Encoder) Err() error {
	if len(e.errs) == 0 {
		return nil
	}
	return fmt.Errorf("ddb: encode item: %w", errors.Join(e.errs...))
}

// Decoder reads typed attributes from an item and collects every problem,
// so a malformed item reports all bad attributes at once:
//
//	d := ddb.NewDecoder(item)
//	it := X{ID: d.UUID("id"), ReadAt: d.TimePtr("read_at")}
//	return it, d.Err()
//
// A missing non-nullable attribute is an error; a missing (or NULL)
// nullable attribute decodes as nil.
type Decoder struct {
	item map[string]types.AttributeValue
	errs []error
}

// NewDecoder returns a Decoder for item.
func NewDecoder(item map[string]types.AttributeValue) *Decoder {
	return &Decoder{item: item}
}

// Err returns every problem found so far, or nil.
func (d *Decoder) Err() error {
	if len(d.errs) == 0 {
		return nil
	}
	return fmt.Errorf("ddb: decode item: %w", errors.Join(d.errs...))
}

func (d *Decoder) failf(name, format string, args ...any) {
	d.errs = append(d.errs, fmt.Errorf("attribute %q: "+format, append([]any{name}, args...)...))
}

// present returns the attribute, or ok=false when it is missing or NULL.
func (d *Decoder) present(name string) (types.AttributeValue, bool) {
	av, ok := d.item[name]
	if !ok {
		return nil, false
	}
	if _, isNull := av.(*types.AttributeValueMemberNULL); isNull {
		return nil, false
	}
	return av, true
}

func (d *Decoder) required(name string) (types.AttributeValue, bool) {
	av, ok := d.present(name)
	if !ok {
		d.failf(name, "missing")
	}
	return av, ok
}

func (d *Decoder) s(name string, av types.AttributeValue) (string, bool) {
	v, ok := av.(*types.AttributeValueMemberS)
	if !ok {
		d.failf(name, "want type S, got %T", av)
		return "", false
	}
	return v.Value, true
}

func (d *Decoder) str(name string, av types.AttributeValue) string {
	v, _ := d.s(name, av)
	return v
}

func (d *Decoder) int(name string, av types.AttributeValue) int64 {
	v, ok := av.(*types.AttributeValueMemberN)
	if !ok {
		d.failf(name, "want type N, got %T", av)
		return 0
	}
	n, err := strconv.ParseInt(v.Value, 10, 64)
	if err != nil {
		d.failf(name, "%q is not an int64", v.Value)
	}
	return n
}

func (d *Decoder) bool(name string, av types.AttributeValue) bool {
	v, ok := av.(*types.AttributeValueMemberBOOL)
	if !ok {
		d.failf(name, "want type BOOL, got %T", av)
		return false
	}
	return v.Value
}

func (d *Decoder) time(name string, av types.AttributeValue) time.Time {
	s, ok := d.s(name, av)
	if !ok {
		return time.Time{}
	}
	t, err := time.Parse(TimeLayout, s)
	if err != nil {
		d.failf(name, "%q is not in the form %s", s, TimeLayout)
		return time.Time{}
	}
	return t
}

func (d *Decoder) uuid(name string, av types.AttributeValue) uuid.UUID {
	s, ok := d.s(name, av)
	if !ok {
		return uuid.Nil
	}
	u, err := uuid.Parse(s)
	if err != nil || u.String() != s {
		d.failf(name, "%q is not a canonical lower-case UUID", s)
		return uuid.Nil
	}
	return u
}

// String decodes a required S attribute.
func (d *Decoder) String(name string) string {
	if av, ok := d.required(name); ok {
		return d.str(name, av)
	}
	return ""
}

// StringPtr decodes a nullable S attribute.
func (d *Decoder) StringPtr(name string) *string {
	if av, ok := d.present(name); ok {
		v := d.str(name, av)
		return &v
	}
	return nil
}

// Int decodes a required N attribute as int64.
func (d *Decoder) Int(name string) int64 {
	if av, ok := d.required(name); ok {
		return d.int(name, av)
	}
	return 0
}

// IntPtr decodes a nullable N attribute as int64.
func (d *Decoder) IntPtr(name string) *int64 {
	if av, ok := d.present(name); ok {
		v := d.int(name, av)
		return &v
	}
	return nil
}

// Bool decodes a required BOOL attribute.
func (d *Decoder) Bool(name string) bool {
	if av, ok := d.required(name); ok {
		return d.bool(name, av)
	}
	return false
}

// BoolPtr decodes a nullable BOOL attribute.
func (d *Decoder) BoolPtr(name string) *bool {
	if av, ok := d.present(name); ok {
		v := d.bool(name, av)
		return &v
	}
	return nil
}

// Time decodes a required time attribute (TimeLayout); the result is UTC.
func (d *Decoder) Time(name string) time.Time {
	if av, ok := d.required(name); ok {
		return d.time(name, av)
	}
	return time.Time{}
}

// TimePtr decodes a nullable time attribute (TimeLayout).
func (d *Decoder) TimePtr(name string) *time.Time {
	if av, ok := d.present(name); ok {
		v := d.time(name, av)
		return &v
	}
	return nil
}

// UUID decodes a required UUID attribute.
func (d *Decoder) UUID(name string) uuid.UUID {
	if av, ok := d.required(name); ok {
		return d.uuid(name, av)
	}
	return uuid.Nil
}

// UUIDPtr decodes a nullable UUID attribute.
func (d *Decoder) UUIDPtr(name string) *uuid.UUID {
	if av, ok := d.present(name); ok {
		v := d.uuid(name, av)
		return &v
	}
	return nil
}
