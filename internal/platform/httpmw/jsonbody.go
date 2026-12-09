package httpmw

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// ErrTrailingData is the error (a domain.InvalidArgument for "body") of a
// JSON request body with data after its first value.
var ErrTrailingData = domain.InvalidArgument(domain.FieldError{
	Field:   "body",
	Message: "must be exactly one JSON value; there is data after it",
})

// SingleJSONBody rejects a JSON request body (Content-Type application/json
// or +json) that has anything but whitespace after its first value, such
// as `{"a":1}{"b":2}`: the request validator and the generated decoders
// read the first value and silently ignore the rest. The body is read
// here (after BodyLimit, whose *http.MaxBytesError is written as is) and
// handed on unchanged; a body that is not valid JSON is passed on for the
// validator to report.
func SingleJSONBody(writeErr ErrorWriter) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody || !isJSON(r.Header.Get("Content-Type")) {
				next.ServeHTTP(w, r)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			if hasTrailingData(body) {
				writeErr(w, r, ErrTrailingData)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// hasTrailingData reports whether body starts with one valid JSON value
// followed by anything other than whitespace.
func hasTrailingData(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	var first json.RawMessage
	if err := dec.Decode(&first); err != nil {
		return false // not JSON at all: the validator reports it
	}
	_, err := dec.Token()
	return !errors.Is(err, io.EOF)
}

func isJSON(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mt == "application/json" || strings.HasSuffix(mt, "+json"))
}
