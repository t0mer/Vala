package logx

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedaction(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelInfo, "123:SECRET", "")
	err := errors.New(`Post "https://api.telegram.org/bot123:SECRET/getUpdates": timeout`)
	log.Error("token 123:SECRET seen", "error", err, "value", "123:SECRET")
	log.With("e", err).Info("again")
	out := buf.String()
	if strings.Contains(out, "SECRET") || strings.Contains(out, "api.telegram.org") {
		t.Errorf("leaked: %s", out)
	}
	if !strings.Contains(out, "timeout") {
		t.Errorf("error text lost: %s", out)
	}
}
