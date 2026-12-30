package telegram

import (
	"context"
	"html"
	"slices"
	"strings"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
)

const upcomingDays = 14

// lines collects a long answer and sends it in as few messages as fit.
type lines struct {
	s      *Service
	chatID int64
	parts  []string
	length int
}

func (l *lines) add(ctx context.Context, line string) {
	if l.length+visible(line)+1 > textLimit {
		l.flush(ctx)
	}
	l.parts = append(l.parts, line)
	l.length += visible(line) + 1
}

func (l *lines) flush(ctx context.Context) {
	if len(l.parts) > 0 {
		l.s.reply(ctx, l.chatID, strings.Join(l.parts, "\n"))
	}
	l.parts, l.length = nil, 0
}

// upcoming lists the next two weeks of releases.
func (s *Service) upcoming(ctx context.Context, a asked) {
	s.typing(ctx, a.chatID)
	calendar, err := s.requests.Catalog().Arr.Calendar(ctx, upcomingDays)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	items := slices.DeleteFunc(calendar.Items, func(c arr.CalendarItem) bool {
		return arr.TypeOf(c.Service) != arr.Radarr && arr.TypeOf(c.Service) != arr.Sonarr
	})
	incomplete := slices.ContainsFunc(calendar.Degraded, func(id string) bool {
		return strings.HasPrefix(id, arr.Radarr) || strings.HasPrefix(id, arr.Sonarr)
	})
	switch {
	case len(items) == 0 && incomplete:
		// Silence from a service is not an empty calendar.
		s.reply(ctx, a.chatID, i18n.T(a.lang, "check_failed"))
		return
	case len(items) == 0:
		s.reply(ctx, a.chatID, i18n.T(a.lang, "nothing_upcoming"))
		return
	}
	slices.SortStableFunc(items, func(x, y arr.CalendarItem) int { return x.Date.Compare(y.Date) })

	out := &lines{s: s, chatID: a.chatID}
	out.add(ctx, "<b>"+html.EscapeString(i18n.T(a.lang, "upcoming_title"))+"</b>")
	day := ""
	for _, c := range items {
		if date := c.Date.In(s.cfg.Location).Format("02.01"); date != day {
			day = date
			out.add(ctx, "\n<b>"+date+"</b>")
		}
		line := "🎬 " + i18n.Isolate(cut(c.Title, 100))
		if arr.TypeOf(c.Service) == arr.Sonarr {
			line = "📺 " + i18n.Isolate(cut(c.SeriesTitle, 100)) + " " + episodeCode(c.Season, c.Episode)
		}
		if c.HasFile {
			line += " ✅"
		}
		out.add(ctx, html.EscapeString(line))
	}
	if incomplete {
		out.add(ctx, "\n"+html.EscapeString(i18n.T(a.lang, "list_incomplete")))
	}
	out.flush(ctx)
}

func episodeCode(season, episode int) string {
	pad := func(n int) string {
		if n < 10 {
			return "0" + itoa(n)
		}
		return itoa(n)
	}
	return "S" + pad(season) + "E" + pad(episode)
}

// health tells the approver how the services, labels and disks are.
func (s *Service) health(ctx context.Context, a asked) {
	s.typing(ctx, a.chatID)
	health, err := s.requests.Catalog().Arr.Health(ctx)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	out := &lines{s: s, chatID: a.chatID}
	heading := func(key string) {
		out.add(ctx, "<b>"+html.EscapeString(i18n.T(a.lang, key))+"</b>")
	}

	heading("health_services")
	for _, service := range health.Services {
		line := "✅ " + service.Service
		if service.Version != "" {
			line += " " + service.Version
		}
		if !service.OK {
			line = "❌ " + service.Service
			// Only the kind of failure: a detail can hold addresses.
			if service.Error != nil {
				line += ": " + service.Error.Kind
			}
		}
		out.add(ctx, html.EscapeString(cut(line, 200)))
	}

	out.add(ctx, "")
	heading("health_labels")
	problems, err := s.requests.Verify(ctx)
	if err != nil {
		s.log.Warn("checking labels", "error", err)
		out.add(ctx, html.EscapeString(i18n.T(a.lang, "check_failed")))
	}
	for _, p := range problems {
		out.add(ctx, "⚠️ "+html.EscapeString(cut(p, 500)))
	}
	if err == nil && len(problems) == 0 {
		out.add(ctx, html.EscapeString(i18n.T(a.lang, "health_labels_ok")))
	}

	if len(health.Disks.Items) > 0 {
		out.add(ctx, "")
		heading("health_disks")
		for _, disk := range health.Disks.Items {
			free := disk.FreeSpace >> 30
			line := i18n.T(a.lang, "disk_line", "path", i18n.Isolate(cut(strings.Join(disk.Mounts, ", "), 200)), "free", free)
			if free < int64(s.cfg.MinFreeGB) {
				line = "⚠️ " + line
			}
			out.add(ctx, html.EscapeString(line))
		}
	}
	out.flush(ctx)
}
