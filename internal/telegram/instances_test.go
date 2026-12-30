package telegram

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/tracker"
	"github.com/t0mer/vala/test/fakearr"
)

// twoInstances gives each service a Kids and a Parents instance, each holding
// the tag of its own label.
func twoInstances(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"parents-movies", "kids-movies"}
	h.cfg.LabelsShows = []string{"parents-tv", "kids-tv"}
	h.arr.Split(arr.Radarr, "Kids", "Parents")
	h.arr.Split(arr.Sonarr, "Kids", "Parents")
	h.arr.Lock(func() {
		for id, tag := range map[string]string{"radarr/Kids": "kids-movies", "radarr/Parents": "parents-movies", "sonarr/Kids": "kids-tv", "sonarr/Parents": "parents-tv"} {
			o := h.arr.Options[id]
			o.Tags = []string{tag}
			h.arr.Options[id] = o
		}
	})
	return h
}

var dune = request.Media{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 438631}}

func TestLabelPicksTheInstance(t *testing.T) {
	ctx := context.Background()
	for label, instance := range map[string]string{"kids-movies": "Kids", "parents-movies": "Parents"} {
		t.Run(label, func(t *testing.T) {
			h := twoInstances(t)
			h.arr.Lock(func() {
				h.arr.Catalog = []fakearr.Title{{Kind: arr.Movie, Title: dune.Title, Year: dune.Year, IDs: dune.IDs}}
			})
			r, err := h.requests.Draft(ctx, dune, request.OpAdd, request.Requester{ChatID: member, UserID: member, Lang: "en"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.requests.Submit(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := h.requests.SetLabel(ctx, r.ID, label); err != nil {
				t.Fatal(err)
			}
			if _, err := h.requests.Approve(ctx, r.ID, approver); err != nil {
				t.Fatal(err)
			}
			added := h.arr.Applied("add_media")
			if len(added) != 1 || added[0].Args["service"] != "radarr" || added[0].Args["instance"] != instance {
				t.Fatalf("%+v", added)
			}
			h.waitState(t, r.ID, request.Searching)
			got, err := h.requests.Store().Request(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Instance != "radarr/"+instance || got.Service != arr.Radarr {
				t.Errorf("%q %q", got.Service, got.Instance)
			}

			// The tracker follows it in that instance.
			h.arr.Lock(func() {
				item := h.arr.Items[0]
				item.HasFile, item.Quality = true, "WEBDL-1080p"
			})
			tracker.New(h.cfg, h.requests, h.svc, h.svc.log).Tick(ctx)
			h.waitState(t, r.ID, request.Ready)
		})
	}
}

func TestTitleInEitherInstanceIsFound(t *testing.T) {
	ctx := context.Background()
	for _, instance := range []string{"radarr/Kids", "radarr/Parents"} {
		t.Run(instance, func(t *testing.T) {
			h := twoInstances(t)
			h.arr.Lock(func() {
				title := fakearr.Title{Kind: arr.Movie, Title: dune.Title, Year: dune.Year, IDs: dune.IDs}
				h.arr.Catalog = []fakearr.Title{title}
				h.arr.Items = []*fakearr.Item{{Title: title, Instance: instance, ID: 3, HasFile: true}}
			})
			found, err := h.requests.Catalog().Find(ctx, request.Query{Title: "Dune", Year: 2021, Kind: arr.Movie})
			if err != nil || found.Exact == nil {
				t.Fatal(found, err)
			}
			status, err := h.requests.Catalog().Check(ctx, found.Exact)
			if err != nil || status.State != request.Available {
				t.Errorf("%+v, %v", status, err)
			}
			if found.Exact.Ref.Service != instance {
				t.Errorf("ref %+v", found.Exact.Ref)
			}
		})
	}
}

// The one with the file wins, whichever instance the search named first.
func TestFurthestInstanceWins(t *testing.T) {
	ctx := context.Background()
	h := twoInstances(t)
	title := fakearr.Title{Kind: arr.Movie, Title: dune.Title, Year: dune.Year, IDs: dune.IDs}
	h.arr.Lock(func() {
		h.arr.Catalog = []fakearr.Title{title}
		h.arr.Items = []*fakearr.Item{
			{Title: title, Instance: "radarr/Kids", ID: 3},
			{Title: title, Instance: "radarr/Parents", ID: 4, HasFile: true},
		}
	})
	found, err := h.requests.Catalog().Find(ctx, request.Query{Title: "Dune", Year: 2021, Kind: arr.Movie})
	if err != nil || found.Exact == nil {
		t.Fatal(found, err)
	}
	status, err := h.requests.Catalog().Check(ctx, found.Exact)
	if err != nil || status.State != request.Available || found.Exact.Ref.Service != "radarr/Parents" {
		t.Errorf("%+v %+v %v", status, found.Exact.Ref, err)
	}
}

func TestSetupWithInstances(t *testing.T) {
	ctx := context.Background()
	h := twoInstances(t)
	if problems, err := h.requests.Verify(ctx); err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	h.arr.Lock(func() {
		o := h.arr.Options["radarr/Kids"]
		o.Tags = []string{"parents-movies"}
		h.arr.Options["radarr/Kids"] = o
		o = h.arr.Options["sonarr/Parents"]
		o.RootFolders = append(o.RootFolders, arr.RootFolder{Path: "/other"})
		h.arr.Options["sonarr/Parents"] = o
	})
	problems, err := h.requests.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{
		`"parents-movies" is in radarr/Kids, radarr/Parents`,
		`tag "kids-movies" is in none of radarr/Kids, radarr/Parents`,
		`sonarr/Parents: set LABEL_ROOT_FOLDERS for "parents-tv"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	target, err := h.requests.Target(ctx, arr.Movie, "")
	if err != nil || slices.Contains(target.Labels, "parents-movies") {
		t.Errorf("%+v, %v", target, err)
	}
}

// Added by hand to one instance while the request waited for approval.
func TestNotAddedASecondTime(t *testing.T) {
	ctx := context.Background()
	h := twoInstances(t)
	title := fakearr.Title{Kind: arr.Movie, Title: dune.Title, Year: dune.Year, IDs: dune.IDs}
	h.arr.Lock(func() { h.arr.Catalog = []fakearr.Title{title} })
	r, err := h.requests.Draft(ctx, dune, request.OpAdd, request.Requester{ChatID: member, UserID: member, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.requests.Submit(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.requests.SetLabel(ctx, r.ID, "kids-movies"); err != nil {
		t.Fatal(err)
	}
	h.arr.Lock(func() { h.arr.Items = []*fakearr.Item{{Title: title, Instance: "radarr/Parents", ID: 3}} })
	if _, err := h.requests.Approve(ctx, r.ID, approver); err == nil || !strings.Contains(err.Error(), "radarr/Parents") {
		t.Error(err)
	}
	if added := h.arr.Applied("add_media"); len(added) != 0 {
		t.Errorf("%+v", added)
	}
	h.waitState(t, r.ID, request.Failed)
}

// The merged record names one instance; the other's seasons are counted
// from its episodes.
func TestSeasonsOfTheOtherInstance(t *testing.T) {
	ctx := context.Background()
	h := twoInstances(t)
	title := fakearr.Title{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 371980}}
	h.arr.Lock(func() {
		h.arr.Catalog = []fakearr.Title{title}
		h.arr.Items = []*fakearr.Item{
			{Title: title, Instance: "sonarr/Kids", ID: 3, Seasons: []arr.Season{{Season: 1, Aired: 2}}},
			{Title: title, Instance: "sonarr/Parents", ID: 4, Seasons: []arr.Season{
				{Season: 1, Monitored: true, Aired: 2, OnDisk: 2}, {Season: 2, Aired: 3},
			}},
		}
	})
	m := request.Media{Kind: arr.Series, Title: title.Title, Year: title.Year, IDs: title.IDs,
		Ref: &arr.Ref{Service: "sonarr/Parents", ID: "4"}}
	seasons, err := h.requests.Catalog().Seasons(ctx, &m)
	if err != nil || len(seasons) != 2 || seasons[0].OnDisk != 2 || seasons[1].Aired != 3 || seasons[1].OnDisk != 0 {
		t.Errorf("%+v, %v", seasons, err)
	}
	status, err := h.requests.Catalog().Check(ctx, &m)
	if err != nil || status.State != request.Partial || len(status.Seasons) != 2 {
		t.Errorf("%+v, %v", status, err)
	}
}

func TestYearIsNotRepeated(t *testing.T) {
	h := twoInstances(t)
	h.arr.Lock(func() {
		h.arr.Catalog = []fakearr.Title{{Kind: arr.Series, Title: "The Smurfs (2021)", Year: 2021, IDs: arr.IDs{TVDB: 5}}}
	})
	found, err := h.requests.Catalog().Find(context.Background(), request.Query{Title: "The Smurfs", Kind: arr.Series})
	if err != nil || found.Exact == nil || found.Exact.Title != "The Smurfs" {
		t.Errorf("%+v, %v", found, err)
	}
}
