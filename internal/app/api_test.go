package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/bankai-tensei/go-keyway/internal/apperr"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/httpmw"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// testConfig is a complete config.API. The stores are configured but never
// reached: connections are made lazily, and these tests only hit endpoints
// that do not touch a store. The ports are unused ones, so a test that did
// reach a store fails instead of touching a developer's database.
func testConfig() config.API {
	return config.API{
		Port:         0,
		LogLevel:     slog.LevelDebug,
		MaxBodyBytes: 1 << 20,
		Postgres: config.Postgres{
			Dialect:  config.DialectPostgres,
			URL:      "postgres://app:app@localhost:1/app?sslmode=disable",
			MaxConns: 2,
		},
		Dynamo: config.Dynamo{TablePrefix: "go-keyway-test", Endpoint: "http://localhost:1"},
		Jobs:   config.Jobs{Mode: config.JobModeInline},
	}
}

// panicServer panics in every operation.
type panicServer struct{ *handler.Server }

func (panicServer) GetHealthz(context.Context, api.GetHealthzRequestObject) (api.GetHealthzResponseObject, error) {
	panic("handler exploded")
}

func TestMiddlewareOrder(t *testing.T) {
	chain := apiMiddleware(testConfig(), slog.New(slog.DiscardHandler), apperr.NewResponder(slog.New(slog.DiscardHandler)), nil)
	var names []string
	for _, m := range chain {
		names = append(names, m.name)
	}
	want := []string{"request-id", "access-log", "recover", "body-limit", "single-json-body", "authenticate", "openapi-validator"}
	if !slices.Equal(names, want) {
		t.Fatalf("middleware order = %v, want %v", names, want)
	}
}

func TestHealthz(t *testing.T) {
	h, cleanup, err := NewAPI(context.Background(), testConfig(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cleanup(context.Background()) }()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("GET /healthz = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(httpmw.RequestIDHeader) == "" {
		t.Fatal("missing X-Request-Id")
	}

	// Uptime checkers and CDNs probe with HEAD.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /healthz = %d %q, want 200 without a body", rec.Code, rec.Body.String())
	}
}

// Every non-2xx response must be problem+json carrying the request ID that
// is also in the X-Request-Id header and the log.
func TestNon2xxIsProblemJSON(t *testing.T) {
	tests := []struct {
		name       string
		server     api.StrictServerInterface
		method     string
		path       string
		url        *url.URL // instead of path, for paths httptest.NewRequest cannot express
		wantStatus int
	}{
		{name: "unknown path", method: http.MethodGet, path: "/nope", wantStatus: http.StatusNotFound},
		{name: "trailing slash", method: http.MethodGet, path: "/healthz/", wantStatus: http.StatusNotFound},
		{name: "wrong method", method: http.MethodPost, path: "/healthz", wantStatus: http.StatusMethodNotAllowed},
		{name: "panicking handler", server: panicServer{handler.NewServer(handler.Deps{})}, method: http.MethodGet, path: "/healthz", wantStatus: http.StatusInternalServerError},
		// What the Lambda adapter (lambdahttp) passes on for raw paths that
		// net/http would not parse: a path that looks like a host, and (below,
		// when the API has an operation on /<resource>/{id}) a path that
		// cannot be unescaped (taken literally).
		{name: "path starting with //", method: http.MethodGet, url: &url.URL{Path: "//evil.example/healthz"}, wantStatus: http.StatusNotFound},
	}
	if p, ok := specPath(t, func(path string, item *openapi3.PathItem) bool {
		return strings.HasSuffix(path, "/{id}") && item.Get != nil
	}); ok {
		tests = append(tests, struct {
			name       string
			server     api.StrictServerInterface
			method     string
			path       string
			url        *url.URL
			wantStatus int
		}{name: "undecodable path parameter", method: http.MethodGet, url: &url.URL{Path: strings.TrimSuffix(p, "{id}") + "%zz"}, wantStatus: http.StatusBadRequest})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			log := logger.New(&logBuf, slog.LevelDebug)
			si := tt.server
			if si == nil {
				si = handler.NewServer(handler.Deps{})
			}
			h, err := newAPIHandler(testConfig(), log, si)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "/", nil)
			if tt.url != nil {
				req.URL, req.RequestURI = tt.url, tt.url.RequestURI()
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			p := assertProblem(t, rec, &logBuf)
			if tt.wantStatus == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "exploded") {
				t.Errorf("500 body leaks the panic value: %s", rec.Body.String())
			}
			if p.Status != tt.wantStatus {
				t.Errorf("problem.status = %d, want %d", p.Status, tt.wantStatus)
			}
		})
	}
}

// A JSON body is exactly one JSON value: data after it is rejected before
// any handler runs (the generated strict handler would decode the first
// value and ignore the rest). It runs on the first operation of the API
// that takes a JSON body, with no services: a request that reached a
// handler would panic (500) instead of the expected 400.
func TestTrailingDataAfterJSONBody(t *testing.T) {
	p, ok := specPath(t, func(_ string, item *openapi3.PathItem) bool {
		return item.Post != nil && item.Post.RequestBody != nil
	})
	if !ok {
		t.Skip("no operation takes a JSON body yet (gen resource adds POST /<resource>)")
	}
	a := newTestAPI(t, handler.Deps{})
	for _, body := range []string{`{}{"x":1}`, `{} 1`, `{}]`} {
		a.expectProblem(t, a.do(t, http.MethodPost, p, body), http.StatusBadRequest, "body")
	}
	// Trailing whitespace is not data: the body passes this check (and is
	// then judged by the schema).
	rec := a.do(t, http.MethodPost, p, "{} \n\t")
	if rec.Code == http.StatusBadRequest && strings.Contains(rec.Body.String(), `"field":"body"`) {
		t.Errorf("trailing whitespace rejected as trailing data: %s", rec.Body.String())
	}
}

// specPath returns the first path of the embedded OpenAPI spec (in sorted
// order) for which match is true. The tests that need an operation of some
// resource use it, so they do not depend on which resources exist; they
// skip while there is none.
func specPath(t *testing.T, match func(path string, item *openapi3.PathItem) bool) (string, bool) {
	t.Helper()
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	m := spec.Paths.Map()
	paths := slices.Sorted(maps.Keys(m))
	for _, p := range paths {
		if match(p, m[p]) {
			return p, true
		}
	}
	return "", false
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, logBuf *bytes.Buffer) api.Problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != apperr.ContentType {
		t.Fatalf("Content-Type = %q, want %q; body %s", ct, apperr.ContentType, rec.Body.String())
	}
	var p api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	id := rec.Header().Get(httpmw.RequestIDHeader)
	if p.RequestID == "" || p.RequestID != id {
		t.Fatalf("problem.request_id = %q, X-Request-Id = %q", p.RequestID, id)
	}
	if p.Title == "" || p.Type == "" {
		t.Errorf("problem missing type/title: %+v", p)
	}
	if !strings.Contains(logBuf.String(), `"request_id":"`+id+`"`) {
		t.Errorf("request ID %q not found in logs:\n%s", id, logBuf.String())
	}
	return p
}

// TestBadParamsDoNotLeakGoIdentifiers: rejected parameters are described in
// API terms. Binding and decoding errors name Go types and packages
// ("*uuid.UUID", strconv), which belong in the log only.
func TestBadParamsDoNotLeakGoIdentifiers(t *testing.T) {
	leaks := []string{"uuid.", "*", "strconv", "invalid syntax", "github.com/", "go-keyway/", "Go struct"}
	item, ok := specPath(t, func(path string, item *openapi3.PathItem) bool {
		return strings.HasSuffix(path, "/{id}") && item.Get != nil
	})
	list, ok2 := specPath(t, func(_ string, item *openapi3.PathItem) bool {
		return item.Get != nil && item.Get.Parameters.GetByInAndName("query", "limit") != nil &&
			item.Get.Parameters.GetByInAndName("query", "cursor") != nil
	})
	if !ok || !ok2 {
		t.Skip("no GET /<resource>/{id} and paged list yet (gen resource adds them)")
	}
	item = strings.TrimSuffix(item, "{id}")
	tests := []struct {
		path      string
		wantField string
	}{
		{item + "not-a-uuid", "id"},
		{item + "12345678-1234-1234-1234-12345678901z", "id"},
		{list + "?limit=abc", "limit"},
		{list + "?limit=1.5", "limit"},
		{list + "?cursor=not-a-cursor", "cursor"},
		{list + "?cursor=AAAA", "cursor"},
	}
	// The real services on unreachable stores: a bad cursor is rejected by
	// the repository before any query (connections are made lazily).
	var logs bytes.Buffer
	h, cleanup, err := NewAPI(context.Background(), testConfig(), logger.New(&logs, slog.LevelDebug))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cleanup(context.Background()) }()
	a := &testAPI{h: h, logs: &logs}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := a.do(t, http.MethodGet, tt.path, nil)
			a.expectProblem(t, rec, http.StatusBadRequest, tt.wantField)
			for _, s := range leaks {
				if strings.Contains(rec.Body.String(), s) {
					t.Errorf("body contains %q: %s", s, rec.Body.String())
				}
			}
		})
	}
}

// TestRequestValidatorChecksUUIDFormat: a malformed UUID in a body field is
// a schema violation with its pointer, not a JSON decoding failure without
// one. The real API has no such field yet (the generator's uuid type will
// add them), so the spec is built here.
func TestRequestValidatorChecksUUIDFormat(t *testing.T) {
	const spec = `
openapi: 3.0.3
info: {title: t, version: "1"}
paths:
  /things:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              additionalProperties: false
              required: [ref]
              properties:
                ref: {type: string, format: uuid}
                parent_ref: {type: string, format: uuid, nullable: true}
      responses:
        "204": {description: ok}
`
	doc, err := openapi3.NewLoader().LoadFromData([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := openapi3.SchemaStringFormats["uuid"]; ok {
		t.Fatal("a process-global uuid format validator is registered; it must be per validator (requestValidatorOptions)")
	}
	var logBuf bytes.Buffer
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := httpmw.Chain(ok,
		httpmw.RequestID(),
		nethttpmiddleware.OapiRequestValidatorWithOptions(doc, requestValidatorOptions(apperr.NewResponder(logger.New(&logBuf, slog.LevelDebug)))),
	)
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/things", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	for _, body := range []string{
		`{"ref":"019b76da-a800-700a-803f-404142434445"}`,
		`{"ref":"019B76DA-A800-700A-803F-404142434445","parent_ref":null}`,
		`{"ref":"00000000-0000-0000-0000-000000000000"}`,
	} {
		if rec := post(body); rec.Code != http.StatusNoContent {
			t.Errorf("valid %s: status %d, body %s", body, rec.Code, rec.Body.String())
		}
	}

	for _, tt := range []struct{ body, field string }{
		{`{"ref":"not-a-uuid"}`, "/ref"},
		{`{"ref":"019b76da-a800-700a-803f-40414243444"}`, "/ref"},
		{`{"ref":"019b76da-a800-700a-803f-404142434445","parent_ref":"019b76daa800700a803f404142434445x"}`, "/parent_ref"},
	} {
		rec := post(tt.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400; body %s", tt.body, rec.Code, rec.Body.String())
		}
		p := assertProblem(t, rec, &logBuf)
		if p.Errors == nil || len(*p.Errors) != 1 || (*p.Errors)[0].Field != tt.field || !strings.Contains((*p.Errors)[0].Message, `format "uuid"`) {
			t.Errorf("%s: errors = %+v, want one error for %s naming the uuid format", tt.body, p.Errors, tt.field)
		}
	}
}
