package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

func TestRequestIDIsAddedToRecords(t *testing.T) {
	var buf bytes.Buffer
	log := logger.New(&buf, slog.LevelInfo)

	ctx := logger.WithRequestID(context.Background(), "req-123")
	log.InfoContext(ctx, "hello", slog.String("k", "v"))
	log.InfoContext(context.Background(), "no id")
	log.DebugContext(ctx, "filtered out")

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), buf.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &second); err != nil {
		t.Fatal(err)
	}
	if first[logger.RequestIDKey] != "req-123" || first["k"] != "v" {
		t.Errorf("first record = %v", first)
	}
	if _, ok := second[logger.RequestIDKey]; ok {
		t.Errorf("second record should have no request_id: %v", second)
	}
}

func TestRequestIDRoundTrip(t *testing.T) {
	if got := logger.RequestID(context.Background()); got != "" {
		t.Fatalf("RequestID(empty) = %q", got)
	}
	if got := logger.RequestID(logger.WithRequestID(context.Background(), "x")); got != "x" {
		t.Fatalf("RequestID = %q, want x", got)
	}
}
