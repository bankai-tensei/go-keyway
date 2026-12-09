package lambdaevent_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

func TestCommandHandler(t *testing.T) {
	var got [][]string
	run := func(_ context.Context, args []string) error {
		got = append(got, args)
		if args[0] == "explode" {
			return errors.New("migration 3 failed: syntax error")
		}
		return nil
	}
	var logs bytes.Buffer
	h := lambdaevent.NewCommandHandler(run, []string{"up"}, logger.New(&logs, slog.LevelDebug))

	// The CDK Trigger invokes without a payload: the default arguments.
	for _, empty := range []string{``, ` `, `null`, `{}`, `{"args":[]}`} {
		got = nil
		out, err := h.Invoke(t.Context(), []byte(empty))
		if err != nil {
			t.Fatalf("event %q: %v", empty, err)
		}
		if len(got) != 1 || !slices.Equal(got[0], []string{"up"}) {
			t.Errorf("event %q ran %v, want [up]", empty, got)
		}
		if string(out) != `{"args":["up"],"ok":true}` {
			t.Errorf("event %q: response %s", empty, out)
		}
	}

	got = nil
	if _, err := h.Invoke(t.Context(), []byte(`{"args":["force","3"]}`)); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got[0], []string{"force", "3"}) {
		t.Errorf("explicit args ran %v", got)
	}

	// A failure is the invocation's error (the Trigger fails the deploy), and logged.
	_, err := h.Invoke(t.Context(), []byte(`{"args":["explode"]}`))
	if err == nil || !strings.Contains(err.Error(), "migration 3 failed") {
		t.Errorf("failure: err = %v", err)
	}
	if !strings.Contains(logs.String(), `"command failed"`) || !strings.Contains(logs.String(), "migration 3 failed") {
		t.Errorf("failure not logged:\n%s", logs.String())
	}

	// Malformed events are rejected without running anything.
	got = nil
	for _, bad := range []string{`{"arg":["up"]}`, `{"args":"up"}`, `["up"]`, `nope`} {
		if _, err := h.Invoke(t.Context(), []byte(bad)); err == nil {
			t.Errorf("event %q: want error", bad)
		}
	}
	if got != nil {
		t.Errorf("malformed events ran %v", got)
	}
}
