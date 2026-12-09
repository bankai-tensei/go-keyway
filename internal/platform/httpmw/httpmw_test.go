package httpmw_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/aws/aws-lambda-go/events"

	"github.com/bankai-tensei/go-keyway/internal/platform/httpmw"
	"github.com/bankai-tensei/go-keyway/internal/platform/lambdahttp"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

func TestRequestID(t *testing.T) {
	var got string
	h := httpmw.RequestID()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = logger.RequestID(r.Context())
	}))

	t.Run("generates UUIDv7", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		id, err := uuid.Parse(got)
		if err != nil || id.Version() != 7 {
			t.Fatalf("id %q is not a UUIDv7 (%v)", got, err)
		}
		if rec.Header().Get(httpmw.RequestIDHeader) != got {
			t.Fatalf("header %q != context %q", rec.Header().Get(httpmw.RequestIDHeader), got)
		}
	})

	t.Run("accepts incoming header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(httpmw.RequestIDHeader, "client-abc_1.2")
		h.ServeHTTP(rec, req)
		if got != "client-abc_1.2" || rec.Header().Get(httpmw.RequestIDHeader) != got {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("rejects malformed incoming header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(httpmw.RequestIDHeader, "bad id\nwith newline")
		h.ServeHTTP(rec, req)
		if _, err := uuid.Parse(got); err != nil {
			t.Fatalf("got %q, want a generated UUID", got)
		}
	})

	t.Run("API Gateway request ID wins", func(t *testing.T) {
		var gotLambda string
		lh := lambdahttp.New(httpmw.RequestID()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			gotLambda = logger.RequestID(r.Context())
		})))
		ev := events.APIGatewayV2HTTPRequest{
			RawPath: "/",
			Headers: map[string]string{"x-request-id": "client-id"},
			RequestContext: events.APIGatewayV2HTTPRequestContext{
				RequestID: "apigw-id",
				HTTP:      events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodGet},
			},
		}
		res, err := lh.Handle(context.Background(), ev)
		if err != nil {
			t.Fatal(err)
		}
		if gotLambda != "apigw-id" || res.Headers[httpmw.RequestIDHeader] != "apigw-id" {
			t.Fatalf("got %q / header %q", gotLambda, res.Headers[httpmw.RequestIDHeader])
		}
	})
}

func TestRecover(t *testing.T) {
	var logBuf bytes.Buffer
	log := logger.New(&logBuf, slog.LevelInfo)
	var gotErr error
	writeErr := func(w http.ResponseWriter, _ *http.Request, err error) {
		gotErr = err
		w.WriteHeader(http.StatusInternalServerError)
	}
	h := httpmw.Recover(log, writeErr)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError || gotErr == nil || !strings.Contains(gotErr.Error(), "boom") {
		t.Fatalf("code=%d err=%v", rec.Code, gotErr)
	}
	if !strings.Contains(logBuf.String(), "panic recovered") || !strings.Contains(logBuf.String(), "stack") {
		t.Fatalf("log = %s", logBuf.String())
	}

	t.Run("ErrAbortHandler is re-panicked", func(t *testing.T) {
		h := httpmw.Recover(log, writeErr)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		}))
		defer func() {
			if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // sentinel identity is the point
				t.Fatalf("recovered %v", v)
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	})
}

func TestAccessLog(t *testing.T) {
	var logBuf bytes.Buffer
	log := logger.New(&logBuf, slog.LevelInfo)
	h := httpmw.Chain(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
			_, _ = io.WriteString(w, "hello")
		}),
		httpmw.RequestID(),
		httpmw.AccessLog(log),
	)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", nil))

	var rec1 map[string]any
	if err := json.Unmarshal(logBuf.Bytes(), &rec1); err != nil {
		t.Fatalf("%v: %s", err, logBuf.String())
	}
	if rec1["status"] != float64(418) || rec1["bytes"] != float64(5) || rec1["path"] != "/x" || rec1["method"] != "POST" {
		t.Errorf("log = %v", rec1)
	}
	if rec1[logger.RequestIDKey] != rec.Header().Get(httpmw.RequestIDHeader) {
		t.Errorf("log request_id %v != header %q", rec1[logger.RequestIDKey], rec.Header().Get(httpmw.RequestIDHeader))
	}
}

func TestBodyLimit(t *testing.T) {
	var readErr error
	h := httpmw.BodyLimit(4)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("12345")))
	var mbe *http.MaxBytesError
	if !errors.As(readErr, &mbe) {
		t.Fatalf("err = %v, want *http.MaxBytesError", readErr)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("1234")))
	if readErr != nil {
		t.Fatalf("err = %v for body within limit", readErr)
	}
}
