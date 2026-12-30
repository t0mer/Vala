package arr_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/test/fakearr"
)

func TestReadsAndSeriesWrites(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	now := time.Now().UTC()
	show := &fakearr.Item{Title: fakearr.Title{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 1}}, ID: 7,
		Seasons: []arr.Season{{Season: 1, OnDisk: 2, Aired: 2}, {Season: 2, Aired: 3}}}
	f.Lock(func() {
		f.Items = []*fakearr.Item{show}
		f.History = []arr.HistoryEntry{{Service: arr.Sonarr, MediaID: "7", At: now, Event: arr.EventImported, DownloadID: "AB"}}
		f.Calendar = []arr.CalendarItem{{Kind: "episode", SeriesTitle: "Severance", Season: 2, Episode: 1, Date: now}}
	})
	ref := arr.Ref{Service: arr.Sonarr, ID: "7"}

	if h, err := c.History(ctx, ref, now.Add(-time.Hour)); err != nil || len(h.Items) != 1 || h.Items[0].DownloadID != "ab" {
		t.Errorf("history: %+v, %v", h, err)
	}
	if cal, err := c.Calendar(ctx, 14); err != nil || len(cal.Items) != 1 || cal.Items[0].SeriesTitle != "Severance" {
		t.Errorf("calendar: %+v, %v", cal, err)
	}
	if h, err := c.Health(ctx); err != nil || len(h.Services) == 0 || h.Disks.Items[0].FreeSpace == 0 {
		t.Errorf("health: %+v, %v", h, err)
	}
	if d, err := c.Diagnose(ctx, ref); err != nil || d.Verdict.Summary == "" {
		t.Errorf("diagnose: %+v, %v", d, err)
	}
	if m, err := c.DetailsByQuery(ctx, "Severance 2022"); err != nil || len(m.Seasons) != 2 {
		t.Errorf("by query: %+v, %v", m, err)
	}
	if res, err := c.MonitorSeason(ctx, ref, 2); err != nil || !res.Applied {
		t.Errorf("monitor: %+v, %v", res, err)
	}
	if res, err := c.TriggerSearch(ctx, ref, 2); err != nil || !res.Applied {
		t.Errorf("search: %+v, %v", res, err)
	}
	applied := f.Applied("trigger_search")
	if len(applied) != 1 || applied[0].Args["season"] != float64(2) {
		t.Errorf("season search args: %+v", applied)
	}
	var toolErr *arr.ToolError
	if _, err := c.Details(ctx, arr.Ref{Service: arr.Sonarr, ID: "99"}); !errors.As(err, &toolErr) || toolErr.Error() == "" {
		t.Errorf("unknown id: %v", err)
	}
	if _, err := c.MonitorSeason(ctx, ref, 9); !errors.As(err, &toolErr) {
		t.Errorf("unknown season: %v", err)
	}
}

func TestAWriteThatIsNotAppliedIsAnError(t *testing.T) {
	ctx := context.Background()
	f, c := newFake(t)
	// The confirmation is rejected when the arguments differ from the preview.
	f.Lock(func() { f.LoseAnswer = "add_media" })
	_, err := c.AddMedia(ctx, arr.Add{Service: arr.Radarr, ExternalID: 348, Tag: "movies"})
	if !errors.Is(err, arr.ErrUnavailable) {
		t.Errorf("a lost answer: %v", err)
	}
}
