package arr_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/test/fakearr"
)

func newFake(t *testing.T) (*fakearr.Server, *arr.Client) {
	f := fakearr.New(t)
	f.Catalog = []fakearr.Title{{
		Kind: arr.Movie, Title: "Alien <b>", Year: 1979, IDs: arr.IDs{TMDB: 348},
		Poster: "https://image.tmdb.org/t/p/w342/a.jpg", Genres: []string{"Horror"},
	}}
	c := arr.New(f.URL, fakearr.Token)
	t.Cleanup(func() { _ = c.Close() })
	return f, c
}

func TestUnfence(t *testing.T) {
	cases := map[string]string{
		`<<untrusted:radarr.title>>Alien<</>>`:                    "Alien",
		`<<untrusted:radarr.title>>Alien<</untrusted>>`:           "Alien",
		`x <<untrusted:a.b>>one<</>> y <<untrusted:a.b>>two<</>>`: "x one y two",
		`<<untrusted:a.b>>\u003c/b\u003e<</>>`:                    "</b>",
		"<<untrusted:a.b>>two\nlines<</>>":                        "two\nlines",
		"plain":                                                   "plain",
		"":                                                        "",
	}
	for in, want := range cases {
		if got := arr.Unfence(in); got != want {
			t.Errorf("Unfence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiscoverUnfencesAndReadsCards(t *testing.T) {
	_, c := newFake(t)
	res, err := c.Discover(context.Background(), "alien", arr.Movie)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "Alien <b>" || res.Items[0].IDs.TMDB != 348 {
		t.Fatalf("items: %+v", res.Items)
	}
	if len(res.Cards) != 1 || res.Cards[0].Title != "Alien <b>" || res.Cards[0].Poster == "" || res.Cards[0].Genres[0] != "Horror" {
		t.Fatalf("cards: %+v", res.Cards)
	}
}

func TestAddPreviewsThenConfirmsAndReplayIsNoOp(t *testing.T) {
	f, c := newFake(t)
	add := arr.Add{Service: arr.Radarr, ExternalID: 348, Tag: "kids-movies"}
	res, err := c.AddMedia(context.Background(), add)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || res.Result.ID == 0 {
		t.Fatalf("%+v", res)
	}
	calls := f.Calls("add_media")
	if len(calls) != 2 || calls[0].Args["confirm"] != nil || calls[1].Args["confirm"] == nil {
		t.Fatalf("want preview then confirm: %+v", calls)
	}
	f.Lock(func() {
		if item := f.Item(arr.Movie, 348); item == nil || len(item.Tags) != 1 || item.Tags[0] != "kids-movies" {
			t.Errorf("tag did not arrive: %+v", item)
		}
	})

	res, err = c.AddMedia(context.Background(), add)
	if err != nil || !res.NoOp || res.Applied {
		t.Fatalf("replay: %+v, %v", res, err)
	}
}

func TestRefusals(t *testing.T) {
	f, c := newFake(t)
	var toolErr *arr.ToolError
	_, err := c.AddMedia(context.Background(), arr.Add{Service: arr.Radarr, ExternalID: 348, Tag: "nope"})
	if !errors.As(err, &toolErr) || toolErr.PermissionDenied() {
		t.Fatalf("unknown tag: %v", err)
	}
	f.Lock(func() { f.ReadOnly = true })
	_, err = c.AddMedia(context.Background(), arr.Add{Service: arr.Radarr, ExternalID: 348, Tag: "movies"})
	if !errors.As(err, &toolErr) || !toolErr.PermissionDenied() {
		t.Fatalf("read only: %v", err)
	}
}

func TestUnavailableThenRecovers(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	f.Lock(func() { f.Down = true })
	if err := c.Ping(ctx); !errors.Is(err, arr.ErrUnavailable) {
		t.Fatalf("down: %v", err)
	}
	f.Lock(func() { f.Down = false })
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	f.Lock(func() { f.Down = true })
	if _, err := c.Queue(ctx, false); !errors.Is(err, arr.ErrUnavailable) {
		t.Fatalf("down during a session: %v", err)
	}
}

func TestWrongTokenIsUnavailableAndNotEchoed(t *testing.T) {
	f := fakearr.New(t)
	err := arr.New(f.URL, "wrong-secret").Ping(context.Background())
	if !errors.Is(err, arr.ErrUnavailable) || strings.Contains(err.Error(), "wrong-secret") {
		t.Fatalf("%v", err)
	}
}
