package lambdahttp_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"github.com/bankai-tensei/go-keyway/internal/platform/lambdahttp"
)

// seen captures what the handler observed.
type seen struct {
	Method    string
	Path      string
	RawQuery  string
	Query     map[string][]string
	Cookie    string
	Cookies   []string
	Accept    []string
	Host      string
	Body      string
	RequestID string
}

func event(mod func(*events.APIGatewayV2HTTPRequest)) events.APIGatewayV2HTTPRequest {
	ev := events.APIGatewayV2HTTPRequest{
		Version:  "2.0",
		RawPath:  "/healthz",
		Headers:  map[string]string{"host": "abc.execute-api.ap-northeast-1.amazonaws.com"},
		RouteKey: "$default",
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			Stage:      "$default",
			RequestID:  "apigw-req-1",
			DomainName: "abc.execute-api.ap-northeast-1.amazonaws.com",
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method:   http.MethodGet,
				Path:     "/healthz",
				Protocol: "HTTP/1.1",
				SourceIP: "203.0.113.1",
			},
		},
	}
	if mod != nil {
		mod(&ev)
	}
	return ev
}

// The raw path is always a path: never parsed as a URL (no host or scheme
// can come from it), escapes decoded like net/http does, and a path that
// cannot be decoded is passed on literally instead of failing the
// invocation (which API Gateway would answer with its own 500).
func TestRequestPath(t *testing.T) {
	for _, tt := range []struct {
		rawPath, path, escaped, host string
	}{
		{"/healthz", "/healthz", "/healthz", "abc.execute-api.ap-northeast-1.amazonaws.com"},
		{"//evil.example/healthz", "//evil.example/healthz", "//evil.example/healthz", "abc.execute-api.ap-northeast-1.amazonaws.com"},
		{"/bookmarks/a%2Fb", "/bookmarks/a/b", "/bookmarks/a%2Fb", "abc.execute-api.ap-northeast-1.amazonaws.com"},
		{"/notes/caf%C3%A9", "/notes/café", "/notes/caf%C3%A9", "abc.execute-api.ap-northeast-1.amazonaws.com"},
		{"/bookmarks/%zz", "/bookmarks/%zz", "/bookmarks/%25zz", "abc.execute-api.ap-northeast-1.amazonaws.com"},
		{"/a?b", "/a?b", "/a%3Fb", "abc.execute-api.ap-northeast-1.amazonaws.com"},
	} {
		t.Run(tt.rawPath, func(t *testing.T) {
			var got *http.Request
			a := lambdahttp.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r }))
			if _, err := a.Handle(t.Context(), event(func(e *events.APIGatewayV2HTTPRequest) { e.RawPath = tt.rawPath })); err != nil {
				t.Fatalf("Handle = %v, want the request served", err)
			}
			if got.URL.Path != tt.path || got.URL.EscapedPath() != tt.escaped || got.URL.Host != "" || got.URL.Scheme != "" || got.Host != tt.host {
				t.Errorf("URL path %q escaped %q, URL host %q scheme %q, Host %q; want path %q escaped %q, Host %q",
					got.URL.Path, got.URL.EscapedPath(), got.URL.Host, got.URL.Scheme, got.Host, tt.path, tt.escaped, tt.host)
			}
			if got.RequestURI != tt.escaped {
				t.Errorf("RequestURI = %q, want %q", got.RequestURI, tt.escaped)
			}
		})
	}
}

func TestRequestConversion(t *testing.T) {
	tests := []struct {
		name  string
		event events.APIGatewayV2HTTPRequest
		check func(t *testing.T, s seen)
	}{
		{
			name:  "default stage keeps path",
			event: event(nil),
			check: func(t *testing.T, s seen) {
				if s.Method != http.MethodGet || s.Path != "/healthz" {
					t.Errorf("method/path = %s %s", s.Method, s.Path)
				}
				if s.Host != "abc.execute-api.ap-northeast-1.amazonaws.com" {
					t.Errorf("host = %q", s.Host)
				}
			},
		},
		{
			name: "named stage prefix is stripped",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.RequestContext.Stage = "prod"
				e.RawPath = "/prod/notes/1"
			}),
			check: func(t *testing.T, s seen) {
				if s.Path != "/notes/1" {
					t.Errorf("path = %q, want /notes/1", s.Path)
				}
			},
		},
		{
			name: "rawQueryString preserved exactly",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.RawQueryString = "b=2&a=1&a=%2F&c=x+y&empty="
			}),
			check: func(t *testing.T, s seen) {
				if s.RawQuery != "b=2&a=1&a=%2F&c=x+y&empty=" {
					t.Errorf("raw query = %q", s.RawQuery)
				}
				if !reflect.DeepEqual(s.Query["a"], []string{"1", "/"}) || s.Query["c"][0] != "x y" {
					t.Errorf("query = %v", s.Query)
				}
			},
		},
		{
			name: "cookies array becomes Cookie header",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.Cookies = []string{"a=1", "b=two"}
			}),
			check: func(t *testing.T, s seen) {
				if s.Cookie != "a=1; b=two" {
					t.Errorf("Cookie = %q", s.Cookie)
				}
				if !reflect.DeepEqual(s.Cookies, []string{"a=1", "b=two"}) {
					t.Errorf("parsed cookies = %v", s.Cookies)
				}
			},
		},
		{
			name: "comma-joined multi-value header kept as one value",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.Headers["accept"] = "application/json, text/plain"
			}),
			check: func(t *testing.T, s seen) {
				if !reflect.DeepEqual(s.Accept, []string{"application/json, text/plain"}) {
					t.Errorf("Accept = %q", s.Accept)
				}
			},
		},
		{
			name: "base64 body is decoded",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.RequestContext.HTTP.Method = http.MethodPost
				e.Body = base64.StdEncoding.EncodeToString([]byte{0x00, 0xff, 'h', 'i'})
				e.IsBase64Encoded = true
			}),
			check: func(t *testing.T, s seen) {
				if s.Method != http.MethodPost || s.Body != "\x00\xffhi" {
					t.Errorf("method/body = %s %q", s.Method, s.Body)
				}
			},
		},
		{
			name: "plain body is passed through",
			event: event(func(e *events.APIGatewayV2HTTPRequest) {
				e.RequestContext.HTTP.Method = http.MethodPut
				e.Body = `{"title":"x"}`
			}),
			check: func(t *testing.T, s seen) {
				if s.Body != `{"title":"x"}` {
					t.Errorf("body = %q", s.Body)
				}
			},
		},
		{
			name:  "API Gateway request ID is on the context",
			event: event(nil),
			check: func(t *testing.T, s seen) {
				if s.RequestID != "apigw-req-1" {
					t.Errorf("RequestID = %q", s.RequestID)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s seen
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				s = seen{
					Method:    r.Method,
					Path:      r.URL.Path,
					RawQuery:  r.URL.RawQuery,
					Query:     r.URL.Query(),
					Cookie:    r.Header.Get("Cookie"),
					Accept:    r.Header.Values("Accept"),
					Host:      r.Host,
					Body:      string(b),
					RequestID: lambdahttp.RequestID(r.Context()),
				}
				for _, c := range r.Cookies() {
					s.Cookies = append(s.Cookies, c.Name+"="+c.Value)
				}
			})
			if _, err := lambdahttp.New(h).Handle(context.Background(), tt.event); err != nil {
				t.Fatal(err)
			}
			tt.check(t, s)
		})
	}
}

func TestResponseConversion(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00}
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    events.APIGatewayV2HTTPResponse
	}{
		{
			name: "json text body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"ok":true}`)
			},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode: 201,
				Headers:    map[string]string{"Content-Type": "application/json"},
				Body:       `{"ok":true}`,
			},
		},
		{
			name: "problem+json is text",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{}`)
			},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode: 404,
				Headers:    map[string]string{"Content-Type": "application/problem+json"},
				Body:       `{}`,
			},
		},
		{
			name: "binary body is base64",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(png)
			},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode:      200,
				Headers:         map[string]string{"Content-Type": "image/png"},
				Body:            base64.StdEncoding.EncodeToString(png),
				IsBase64Encoded: true,
			},
		},
		{
			name: "missing content type is sniffed",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(png)
			},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode:      200,
				Headers:         map[string]string{"Content-Type": "image/png"},
				Body:            base64.StdEncoding.EncodeToString(png),
				IsBase64Encoded: true,
			},
		},
		{
			name: "Set-Cookie goes to cookies, multi-value headers are comma-joined",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.SetCookie(w, &http.Cookie{Name: "a", Value: "1"})
				http.SetCookie(w, &http.Cookie{Name: "b", Value: "2", HttpOnly: true})
				w.Header().Add("Vary", "Accept")
				w.Header().Add("Vary", "Origin")
				w.WriteHeader(http.StatusNoContent)
			},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode: 204,
				Headers:    map[string]string{"Vary": "Accept, Origin"},
				Cookies:    []string{"a=1", "b=2; HttpOnly"},
			},
		},
		{
			name:    "no write means 200 with empty body",
			handler: func(http.ResponseWriter, *http.Request) {},
			want: events.APIGatewayV2HTTPResponse{
				StatusCode: 200,
				Headers:    map[string]string{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lambdahttp.New(tt.handler).Handle(context.Background(), event(nil))
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got.Cookies)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestInvalidBase64BodyIsAnError(t *testing.T) {
	ev := event(func(e *events.APIGatewayV2HTTPRequest) {
		e.Body = "!!not base64!!"
		e.IsBase64Encoded = true
	})
	if _, err := lambdahttp.New(http.NotFoundHandler()).Handle(context.Background(), ev); err == nil {
		t.Fatal("want error")
	}
}
