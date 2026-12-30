// Package logx builds the JSON logger and keeps secrets and URLs out of it.
package logx

import (
	"io"
	"log/slog"
	"regexp"
	"strings"
)

var urlPattern = regexp.MustCompile(`https?://[^\s"']+`)

// New returns a JSON logger that replaces every secret with a marker and
// strips URLs from errors: the Telegram bot token is part of every Telegram
// URL.
func New(w io.Writer, level slog.Level, secrets ...string) *slog.Logger {
	var pairs []string
	for _, s := range secrets {
		if s != "" {
			pairs = append(pairs, s, "[redacted]")
		}
	}
	r := strings.NewReplacer(pairs...)

	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Value.Kind() {
			case slog.KindString:
				a.Value = slog.StringValue(r.Replace(a.Value.String()))
			case slog.KindAny:
				if err, ok := a.Value.Any().(error); ok {
					a.Value = slog.StringValue(urlPattern.ReplaceAllString(r.Replace(err.Error()), "[url]"))
				}
			}
			return a
		},
	}))
}
