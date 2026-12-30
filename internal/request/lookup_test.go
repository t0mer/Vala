package request

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/test/fakearr"
)

func catalog(t *testing.T) (*fakearr.Server, Catalog) {
	f := fakearr.New(t)
	film := func(title string, year, tmdb int) fakearr.Title {
		return fakearr.Title{Kind: arr.Movie, Title: title, Year: year, IDs: arr.IDs{TMDB: tmdb},
			Poster: "https://image.tmdb.org/t/p/w342/x.jpg", Overview: "About " + title}
	}
	show := fakearr.Title{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 371980}}
	f.Catalog = []fakearr.Title{film("Dune", 2021, 438631), film("Dune", 1984, 841), film("Dune: Part Two", 2024, 693134), show}
	c := arr.New(f.URL, fakearr.Token)
	t.Cleanup(func() { _ = c.Close() })
	return f, Catalog{Arr: c}
}

func TestFind(t *testing.T) {
	ctx := context.Background()
	f, c := catalog(t)

	got, err := c.Find(ctx, Query{Title: "Dune", Kind: arr.Movie})
	if err != nil || got.Exact != nil || len(got.All) != 3 {
		t.Fatalf("two films are called Dune: %+v, %v", got, err)
	}
	got, err = c.Find(ctx, Query{Title: "dune", Year: 1984})
	if err != nil || got.Exact == nil || got.Exact.ExternalID() != 841 || got.Exact.Poster == "" {
		t.Fatalf("%+v, %v", got, err)
	}
	got, err = c.Find(ctx, Query{Title: "חולית", Alternative: "Severance"})
	if err != nil || got.Exact == nil || got.Exact.Kind != arr.Series {
		t.Fatalf("alternative title: %+v, %v", got, err)
	}
	got, err = c.Find(ctx, Query{Title: "zzz"})
	if err != nil || len(got.All) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}

	f.Lock(func() { f.Degraded = []string{arr.Radarr} })
	if _, err := c.Find(ctx, Query{Title: "Dune", Kind: arr.Movie}); !errors.Is(err, ErrDegraded) {
		t.Fatalf("an outage is not 'not found': %v", err)
	}
}

func TestCheckStates(t *testing.T) {
	ctx := context.Background()
	f, c := catalog(t)
	find := func(title string, year int, kind string) Media {
		t.Helper()
		got, err := c.Find(ctx, Query{Title: title, Year: year, Kind: kind})
		if err != nil || got.Exact == nil {
			t.Fatalf("find %s: %+v, %v", title, got, err)
		}
		return *got.Exact
	}
	check := func(title string, year int, kind string) Status {
		t.Helper()
		m := find(title, year, kind)
		status, err := c.Check(ctx, &m)
		if err != nil {
			t.Fatalf("check %s: %v", title, err)
		}
		return status
	}

	if s := check("Dune", 2021, arr.Movie); s.State != Missing {
		t.Errorf("missing: %+v", s)
	}

	added := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	item := &fakearr.Item{Title: f.Catalog[0], ID: 3, Monitored: true, AddedAt: added}
	f.Lock(func() { f.Items = []*fakearr.Item{item} })
	if s := check("Dune", 2021, arr.Movie); s.State != Tracked || !s.Since.Equal(added) {
		t.Errorf("tracked: %+v", s)
	}

	f.Lock(func() {
		f.Queue = []arr.QueueItem{{Service: arr.Radarr, ID: "1", MediaID: "3", DownloadID: "AB", Status: "downloading", SizeBytes: 100, RemainingBytes: 25}}
	})
	if s := check("Dune", 2021, arr.Movie); s.State != Downloading || s.Progress.Percent() != 75 {
		t.Errorf("downloading: %+v", s)
	}

	f.Lock(func() { item.HasFile, item.Quality, item.SizeBytes, f.Queue = true, "Bluray-1080p", 9<<30, nil })
	if s := check("Dune", 2021, arr.Movie); s.State != Available || s.Quality != "Bluray-1080p" || s.SizeBytes != 9<<30 {
		t.Errorf("available: %+v", s)
	}

	// Only the media server has it.
	f.Lock(func() { f.Items, f.MediaServer = nil, []fakearr.Title{f.Catalog[1]} })
	if s := check("Dune", 1984, arr.Movie); s.State != Available {
		t.Errorf("media server: %+v", s)
	}
	f.Lock(func() { f.MediaServer = []fakearr.Title{{Kind: arr.Movie, Title: "Dune", Year: 1984}} })
	if s := check("Dune", 1984, arr.Movie); s.State != ProbablyAvailable {
		t.Errorf("same name without ids: %+v", s)
	}
	if s := check("Dune", 2021, arr.Movie); s.State != Missing {
		t.Errorf("another year is another film: %+v", s)
	}

	series := &fakearr.Item{Title: f.Catalog[3], ID: 4, Seasons: []arr.Season{{Season: 1, OnDisk: 9, Aired: 9}, {Season: 2, Aired: 10}}}
	f.Lock(func() { f.Items = []*fakearr.Item{series} })
	if s := check("Severance", 2022, arr.Series); s.State != Partial || len(s.Seasons) != 2 {
		t.Errorf("partial: %+v", s)
	}
	f.Lock(func() { series.Seasons[1].OnDisk = 10 })
	if s := check("Severance", 2022, arr.Series); s.State != Available {
		t.Errorf("complete series: %+v", s)
	}
}

func TestCheckNeverReportsMissingDuringAnOutage(t *testing.T) {
	ctx := context.Background()
	f, c := catalog(t)
	m := Media{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 438631}}
	for _, down := range []string{"radarr", "jellyfin", "jellyfin:seasons", "plex"} {
		f.Lock(func() { f.Degraded = []string{down} })
		probe := m
		if _, err := c.Check(ctx, &probe); !errors.Is(err, ErrDegraded) {
			t.Errorf("%s degraded: %v", down, err)
		}
	}
	f.Lock(func() { f.Degraded, f.Down = nil, true })
	if _, err := c.Check(ctx, &m); !errors.Is(err, arr.ErrUnavailable) {
		t.Errorf("down: %v", err)
	}
}
