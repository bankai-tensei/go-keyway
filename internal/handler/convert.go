package handler

// Conversions shared by every resource handler. Mapping between a
// resource's API types and domain types lives in that resource's file.

// value returns *p, or the zero value when p is nil (an optional parameter
// that was not sent).
func value[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// optional returns &v, or nil when v is the zero value (an optional field
// that is omitted from the response).
func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
