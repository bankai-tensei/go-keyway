package contracttest

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// Entities are compared field by field: time.Time and *time.Time by
// instant (time.Time.Equal, so the *time.Location a store returns does not
// matter, but precision does), everything else with reflect.DeepEqual.

var (
	timeType    = reflect.TypeFor[time.Time]()
	timePtrType = reflect.TypeFor[*time.Time]()
	uuidType    = reflect.TypeFor[uuid.UUID]()
)

func checkShape[T any]() error {
	typ := reflect.TypeFor[T]()
	if typ.Kind() != reflect.Struct {
		return fmt.Errorf("type parameter %s must be a struct", typ)
	}
	for f := range typ.Fields() {
		if !f.IsExported() {
			return fmt.Errorf("type parameter %s has unexported field %s", typ, f.Name)
		}
	}
	return nil
}

// diff returns one line per field where got differs from want.
func diff[T any](want, got T) []string {
	wv, gv := reflect.ValueOf(want), reflect.ValueOf(got)
	var out []string
	for i := range wv.NumField() {
		if !fieldEqual(wv.Field(i), gv.Field(i)) {
			out = append(out, fmt.Sprintf("%s: got %s, want %s",
				wv.Type().Field(i).Name, show(gv.Field(i)), show(wv.Field(i))))
		}
	}
	return out
}

func fieldEqual(a, b reflect.Value) bool {
	switch a.Type() {
	case timeType:
		return a.Interface().(time.Time).Equal(b.Interface().(time.Time))
	case timePtrType:
		pa, pb := a.Interface().(*time.Time), b.Interface().(*time.Time)
		if pa == nil || pb == nil {
			return pa == nil && pb == nil
		}
		return pa.Equal(*pb)
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

func show(v reflect.Value) string {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "nil"
		}
		return "&" + show(v.Elem())
	}
	switch x := v.Interface().(type) {
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case string:
		return fmt.Sprintf("%q", x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func showDiff(lines []string) string {
	return "\n\t" + strings.Join(lines, "\n\t")
}

// checkHarness catches harness mistakes up front, so that a broken harness
// is reported as such instead of as a repository bug.
func checkHarness[T any](h Harness[T]) error {
	if h.Repo == nil || h.Reset == nil || h.New == nil || h.Mutate == nil || h.ID == nil {
		return errors.New("harness fields Repo, Reset, New, Mutate and ID must all be set")
	}
	if err := checkShape[T](); err != nil {
		return err
	}
	id := testID(10)
	var errs []error
	for _, n := range []int{1, 2} {
		x := h.New(id, n)
		if got := h.ID(x); got != id {
			errs = append(errs, fmt.Errorf("ID(New(id, %d)) = %s, want id = %s", n, got, id))
			continue
		}
		if d := diff(x, h.New(id, n)); d != nil {
			errs = append(errs, fmt.Errorf("New(id, %d) is not deterministic:%s", n, showDiff(d)))
		}
		errs = append(errs, checkFields(fmt.Sprintf("New(id, %d)", n), x, n%2 == 1, func(string) string {
			return "New must make every nullable field non-nil for odd n and nil for even n"
		})...)

		m := h.Mutate(x)
		if got := h.ID(m); got != id {
			errs = append(errs, fmt.Errorf("harness Mutate changed the ID from %s to %s", id, got))
			continue
		}
		if d := diff(h.New(id, n), x); d != nil {
			errs = append(errs, fmt.Errorf("Mutate(New(id, %d)) modified its argument:%s", n, showDiff(d)))
		}
		before := "nil"
		if n%2 == 1 {
			before = "non-nil"
		}
		errs = append(errs, checkFields(fmt.Sprintf("Mutate(New(id, %d))", n), m, n%2 == 0, func(field string) string {
			return fmt.Sprintf("Mutate must flip every nullable field between nil and non-nil, and New(id, %d).%s is %s (use flip or flipTime)", n, field, before)
		})...)
		xv, mv := reflect.ValueOf(x), reflect.ValueOf(m)
		for i := range xv.NumField() {
			f := xv.Type().Field(i)
			if f.Type == uuidType && xv.Field(i).Interface() == any(id) {
				continue // the ID field
			}
			if fieldEqual(xv.Field(i), mv.Field(i)) {
				errs = append(errs, fmt.Errorf("Mutate(New(id, %d)) left %s unchanged; it must change every field except the ID", n, f.Name))
			}
		}
	}
	return errors.Join(errs...)
}

// checkFields checks that every time in x is normalized and every pointer
// field is non-nil when set is true and nil otherwise; rule(field) says
// why, for the message.
func checkFields[T any](what string, x T, set bool, rule func(field string) string) []error {
	var errs []error
	v := reflect.ValueOf(x)
	for i := range v.NumField() {
		name, fv := v.Type().Field(i).Name, v.Field(i)
		if fv.Kind() == reflect.Pointer && fv.IsNil() == set {
			want := "nil"
			if set {
				want = "non-nil"
			}
			errs = append(errs, fmt.Errorf("%s.%s is %s, want %s: %s", what, name, show(fv), want, rule(name)))
		}
		var t *time.Time
		switch fv.Type() {
		case timeType:
			tt := fv.Interface().(time.Time)
			t = &tt
		case timePtrType:
			t = fv.Interface().(*time.Time)
		}
		if t != nil && !domain.IsNormalizedTime(*t) {
			errs = append(errs, fmt.Errorf("%s.%s = %s is not domain.NormalizeTime'd (UTC, microseconds)", what, name, t.Format(time.RFC3339Nano)))
		}
	}
	return errs
}
