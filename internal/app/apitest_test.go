package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// Helpers shared by the per-resource HTTP tests (<resource>_test.go). They
// drive the real router and middleware chain (newAPIHandler), with services
// built by the test on memory repositories, a servicetest.Clock and
// servicetest.IDs.

// testAPI is the full HTTP stack around the given handler dependencies.
type testAPI struct {
	h    http.Handler
	logs *bytes.Buffer
}

func newTestAPI(t *testing.T, deps handler.Deps) *testAPI {
	t.Helper()
	var logs bytes.Buffer
	h, err := newAPIHandler(testConfig(), logger.New(&logs, slog.LevelDebug), handler.NewServer(deps))
	if err != nil {
		t.Fatal(err)
	}
	return &testAPI{h: h, logs: &logs}
}

// do sends a request. A non-nil body is sent as JSON: a string as is,
// anything else marshaled.
func (a *testAPI) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	switch b := body.(type) {
	case nil:
		r = httptest.NewRequest(method, path, nil)
	case string:
		r = httptest.NewRequest(method, path, strings.NewReader(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		r = httptest.NewRequest(method, path, bytes.NewReader(raw))
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, r)
	if msg := undeclaredStatus(t, r, rec.Code); msg != "" {
		t.Error(msg)
	}
	return rec
}

// specRouter finds the operation of a request in api/openapi.yaml.
var specRouter = sync.OnceValues(func() (routers.Router, error) {
	spec, err := api.GetSpec()
	if err != nil {
		return nil, err
	}
	spec.Servers = nil // as newAPIHandler: match on the path only
	return gorillamux.NewRouter(spec)
})

// undeclaredStatus explains why status is wrong for r when the API answers
// a request to an operation of api/openapi.yaml with a status that the
// operation does not declare (clients generated from the spec would not
// expect it), and is "" otherwise. do fails every HTTP test on it. The
// usual case is a 409 from a workflow (domain.NewConflict, docs/agents/api.md
// 「409 の理由」) on an operation without
// "409": $ref: "#/components/responses/Conflict". Requests that match no
// operation (unknown path, wrong method) are answered by the validator and
// are not checked; neither is 413, which the body-limit middleware returns
// for every operation with a body.
func undeclaredStatus(t *testing.T, r *http.Request, status int) string {
	t.Helper()
	router, err := specRouter()
	if err != nil {
		t.Fatal(err)
	}
	route, _, err := router.FindRoute(r)
	if err != nil || status == http.StatusRequestEntityTooLarge {
		return ""
	}
	if rs := route.Operation.Responses; rs.Status(status) != nil || rs.Default() != nil {
		return ""
	}
	return fmt.Sprintf("%s %s answered %d, which api/openapi.yaml does not declare for this operation: add \"%d\" to its responses ($ref the shared response in components/responses, docs/agents/api.md 「OpenAPI の共有部品」), then make generate",
		r.Method, r.URL.Path, status, status)
}

// expectJSON checks the status and decodes the JSON response body into T.
func expectJSON[T any](t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) T {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, rec.Body.String())
	}
	return v
}

// expectNoContent checks for 204 with an empty body.
func expectNoContent(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("status = %d, body %q; want 204 with no body", rec.Code, rec.Body.String())
	}
}

// expectProblem checks for a problem+json response with wantStatus and,
// if wantField is not empty, a field error naming wantField.
func (a *testAPI) expectProblem(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantField string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, wantStatus, rec.Body.String())
	}
	p := assertProblem(t, rec, a.logs)
	if p.Status != wantStatus {
		t.Errorf("problem.status = %d, want %d", p.Status, wantStatus)
	}
	if wantField == "" {
		return
	}
	if p.Errors != nil {
		for _, fe := range *p.Errors {
			if fe.Field == wantField {
				return
			}
		}
	}
	t.Errorf("problem.errors has no field %q: %s", wantField, rec.Body.String())
}

// jsonObject returns v (a generated request type) as a JSON object, so a
// test can break one field of an otherwise valid body.
func jsonObject(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// with returns a copy of m with key set to v.
func with(m map[string]any, key string, v any) map[string]any {
	c := maps.Clone(m)
	c[key] = v
	return c
}

// without returns a copy of m without key.
func without(m map[string]any, key string) map[string]any {
	c := maps.Clone(m)
	delete(c, key)
	return c
}

func ptr[V any](v V) *V { return &v }

// TestSharedHelpers checks the helpers above on their own. The generated
// <resource>_test.go files use them; this test also keeps them in use in a
// tree without resources (after gen remove-samples), where the linter
// would otherwise report them as unused.
func TestSharedHelpers(t *testing.T) {
	a := newTestAPI(t, handler.Deps{})
	if h := expectJSON[api.Health](t, a.do(t, http.MethodGet, "/healthz", nil), http.StatusOK); h.Status != "ok" {
		t.Errorf("expectJSON decoded %+v", h)
	}
	rec := httptest.NewRecorder()
	rec.WriteHeader(http.StatusNoContent)
	expectNoContent(t, rec)

	m := jsonObject(t, struct {
		A string `json:"a"`
		B *int   `json:"b"`
	}{"x", ptr(1)})
	if got := with(m, "a", "y"); got["a"] != "y" || m["a"] != "x" {
		t.Errorf("with = %v (original %v); want a copy with a = y", got, m)
	}
	if got := without(m, "b"); len(got) != 1 || m["b"] != float64(1) {
		t.Errorf("without = %v (original %v); want a copy without b", got, m)
	}

	// GET /healthz declares 200 and 500 only; unknown paths are not checked.
	healthz := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	if msg := undeclaredStatus(t, healthz, http.StatusOK); msg != "" {
		t.Errorf("undeclaredStatus(GET /healthz, 200) = %q, want none", msg)
	}
	if msg := undeclaredStatus(t, healthz, http.StatusConflict); !strings.Contains(msg, "GET /healthz answered 409, which api/openapi.yaml does not declare") {
		t.Errorf("undeclaredStatus(GET /healthz, 409) = %q, want the undeclared 409 explained", msg)
	}
	if msg := undeclaredStatus(t, httptest.NewRequest(http.MethodGet, "/no-such-path", nil), http.StatusNotFound); msg != "" {
		t.Errorf("undeclaredStatus(unknown path) = %q, want none", msg)
	}
}
