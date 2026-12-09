// Package lambdahttp adapts API Gateway HTTP API (payload format 2.0)
// events to a standard http.Handler.
//
// It replaces the archived github.com/awslabs/aws-lambda-go-api-proxy.
// github.com/aws/aws-lambda-go may be imported only here and in
// internal/platform/lambdaevent (depguard), so cmd/* uses Start and
// InLambda from here instead of calling lambda.Start directly.
package lambdahttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
)

// InLambda reports whether the process runs inside the Lambda runtime.
func InLambda() bool {
	_, ok := os.LookupEnv("AWS_LAMBDA_RUNTIME_API")
	return ok
}

// Start serves h as an API Gateway HTTP API Lambda function. It never returns.
func Start(h http.Handler) {
	lambda.Start(New(h).Handle)
}

// Adapter converts events to requests and recorded responses back to events.
type Adapter struct {
	h http.Handler
}

// New returns an Adapter serving h.
func New(h http.Handler) *Adapter {
	return &Adapter{h: h}
}

type eventKey struct{}

// RequestContext returns the API Gateway request context of the event that
// produced the current request, if any.
func RequestContext(ctx context.Context) (events.APIGatewayV2HTTPRequestContext, bool) {
	rc, ok := ctx.Value(eventKey{}).(events.APIGatewayV2HTTPRequestContext)
	return rc, ok
}

// RequestID returns the API Gateway request ID of the current request, or
// "" when not running behind API Gateway.
func RequestID(ctx context.Context) string {
	rc, _ := RequestContext(ctx)
	return rc.RequestID
}

// Handle is the Lambda handler function.
func (a *Adapter) Handle(ctx context.Context, ev events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	req, err := NewRequest(ctx, ev)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	rec := newRecorder()
	a.h.ServeHTTP(rec, req)
	return rec.response(), nil
}

// NewRequest builds an *http.Request from an API Gateway v2 event. The
// event's request context is attached to the request context (see
// RequestContext and RequestID).
func NewRequest(ctx context.Context, ev events.APIGatewayV2HTTPRequest) (*http.Request, error) {
	rawPath := ev.RawPath
	if rawPath == "" {
		rawPath = "/"
	}
	// For a named stage the raw path starts with "/<stage>"; strip it so the
	// router sees the same paths as locally. The "$default" stage has no
	// prefix.
	if stage := ev.RequestContext.Stage; stage != "" && stage != "$default" {
		prefix := "/" + stage
		if rawPath == prefix {
			rawPath = "/"
		} else if strings.HasPrefix(rawPath, prefix+"/") {
			rawPath = rawPath[len(prefix):]
		}
	}

	// The raw path is a path, never a URL: url.Parse would read
	// "//evil.example/healthz" as host evil.example and path /healthz
	// (net/http keeps it as the path). Keep the query string byte-for-byte
	// as the client sent it.
	u := requestPath(rawPath)
	u.RawQuery = ev.RawQueryString

	body := []byte(ev.Body)
	if ev.IsBase64Encoded {
		var err error
		body, err = base64.StdEncoding.DecodeString(ev.Body)
		if err != nil {
			return nil, fmt.Errorf("lambdahttp: decode base64 body: %w", err)
		}
	}

	method := ev.RequestContext.HTTP.Method
	if method == "" {
		method = http.MethodGet
	}
	ctx = context.WithValue(ctx, eventKey{}, ev.RequestContext)
	req, err := http.NewRequestWithContext(ctx, method, "/", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("lambdahttp: build request: %w", err)
	}
	req.URL = u
	req.RequestURI = u.RequestURI()

	// API Gateway joins repeated headers with commas into one value. A
	// comma-joined value is equivalent under RFC 9110, so it is kept as is.
	for k, v := range ev.Headers {
		req.Header.Set(k, v)
	}
	// Payload 2.0 moves cookies out of the headers into their own array.
	if len(ev.Cookies) > 0 {
		req.Header.Set("Cookie", strings.Join(ev.Cookies, "; "))
	}

	req.Host = req.Header.Get("Host")
	if req.Host == "" {
		req.Host = ev.RequestContext.DomainName
	}
	req.ContentLength = int64(len(body))
	req.RemoteAddr = ev.RequestContext.HTTP.SourceIP
	if p := ev.RequestContext.HTTP.Protocol; p != "" {
		if major, minor, ok := http.ParseHTTPVersion(p); ok {
			req.Proto, req.ProtoMajor, req.ProtoMinor = p, major, minor
		}
	}
	return req, nil
}

// requestPath builds the request URL from an API Gateway raw path (always
// starting with "/", already without the stage prefix). Escapes are
// decoded into Path and the client's spelling kept in RawPath, as net/http
// does. A path that cannot be decoded (an invalid %-escape) is taken
// literally, so the request still goes through the whole handler chain:
// it then matches no route (404) or fails its path parameter's format
// (400), answered as problem+json with a request ID like any other bad
// request, instead of the invocation failing and API Gateway answering
// with its own 500.
func requestPath(rawPath string) *url.URL {
	path, err := url.PathUnescape(rawPath)
	if err != nil {
		return &url.URL{Path: rawPath}
	}
	return &url.URL{Path: path, RawPath: rawPath}
}

// recorder is a minimal http.ResponseWriter that buffers the response.
type recorder struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newRecorder() *recorder {
	return &recorder{header: http.Header{}}
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.status = status
	r.wroteHeader = true
}

func (r *recorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.body.Write(p)
}

func (r *recorder) response() events.APIGatewayV2HTTPResponse {
	status := r.status
	if status == 0 {
		status = http.StatusOK
	}
	body := r.body.Bytes()
	// Mirror net/http: sniff the content type when the handler set none.
	if r.header.Get("Content-Type") == "" && len(body) > 0 {
		r.header.Set("Content-Type", http.DetectContentType(body))
	}

	res := events.APIGatewayV2HTTPResponse{
		StatusCode: status,
		Headers:    map[string]string{},
	}
	for k, vs := range r.header {
		if k == "Set-Cookie" {
			res.Cookies = append(res.Cookies, vs...)
			continue
		}
		res.Headers[k] = strings.Join(vs, ", ")
	}

	if isText(r.header.Get("Content-Type")) && utf8.Valid(body) {
		res.Body = string(body)
	} else {
		res.Body = base64.StdEncoding.EncodeToString(body)
		res.IsBase64Encoded = true
	}
	return res
}

// isText reports whether a body of this content type can be returned as a
// UTF-8 string. Everything else is base64-encoded.
func isText(contentType string) bool {
	if contentType == "" {
		return true // empty body
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch {
	case strings.HasPrefix(mt, "text/"),
		strings.HasSuffix(mt, "+json"),
		strings.HasSuffix(mt, "+xml"),
		mt == "application/json",
		mt == "application/xml",
		mt == "application/javascript",
		mt == "application/x-www-form-urlencoded",
		mt == "application/yaml":
		return true
	}
	return false
}
