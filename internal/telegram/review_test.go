package telegram

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/internal/tracker"
)

func filmDraft(t *testing.T, h *harness, chat int64) store.Request {
	t.Helper()
	r, err := h.requests.Draft(context.Background(), request.Media{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 438631}},
		request.OpAdd, request.Requester{ChatID: chat, UserID: chat, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSecondTapDoesNotCancel(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	r := filmDraft(t, h, member)
	if _, err := h.requests.Submit(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := h.requests.Submit(ctx, r.ID); !errors.Is(err, store.ErrState) || res.Watching {
		t.Errorf("%+v, %v", res, err)
	}
	h.waitState(t, r.ID, request.AwaitingApproval)
}

func TestFailedRequestStillHoldsTheTitleAndExpires(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	r := filmDraft(t, h, member)
	if _, err := h.requests.Submit(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	h.forceState(t, r.ID, request.Failed, "")
	res, err := h.requests.Submit(ctx, filmDraft(t, h, group).ID)
	if err != nil || !res.Watching || res.Request.ID != r.ID {
		t.Fatalf("%+v, %v", res, err)
	}
	h.store.SetClock(func() time.Time { return time.Now().Add(100 * time.Hour) })
	if err := h.requests.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, r.ID, request.Expired)
}

func TestSecondScopeOfASeriesIsStillFetched(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.cfg.LabelsShows = []string{"shows"}
	item := h.managed()
	draft := func(chat int64, scope string) int64 {
		m := request.Media{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: item.IDs}
		r, err := h.requests.Draft(ctx, m, request.OpAdd, request.Requester{ChatID: chat, UserID: chat, Lang: "en"})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.requests.Choose(ctx, r.ID, scope); err != nil {
			t.Fatal(err)
		}
		if _, err := h.requests.Submit(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	id := draft(member, request.ScopeAll)
	if _, err := h.requests.SetLabel(ctx, id, "shows"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.requests.Approve(ctx, id, approver); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, id, request.Searching)
	var searched []any
	for _, c := range h.arr.Applied("trigger_search") {
		searched = append(searched, c.Args["season"])
	}
	if len(searched) != 3 {
		t.Errorf("searched seasons %v, want 1, 2 and 3", searched)
	}
}

func TestAskingForADownloadAddsAWatcher(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	r := filmDraft(t, h, approver+1000)
	if _, err := h.requests.Submit(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	h.forceState(t, r.ID, request.Fetching, "")
	m := request.Media{Kind: arr.Movie, IDs: arr.IDs{TMDB: 438631}}
	if ok, err := h.requests.Watch(ctx, m, store.Watcher{ChatID: member, Lang: "en"}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if list, err := h.requests.Store().Watchers(ctx, r.ID); err != nil || len(list) != 1 {
		t.Errorf("%+v, %v", list, err)
	}
}

func TestLatestSeasonIgnoresAnnouncedSeasons(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	item := h.managed()
	h.arr.Lock(func() {
		item.Seasons = []arr.Season{{Season: 3, Aired: 2, OnDisk: 2}, {Season: 4}}
	})
	r, err := h.requests.Store().CreateRequest(ctx, store.Request{
		State: request.Searching, Kind: arr.Series, Operation: request.OpAdd, Scope: request.ScopeLatest, Season: -1,
		Title: "Severance", Year: 2022, Service: arr.Sonarr, ExternalID: item.IDs.TVDB, ItemID: "7", Lang: "en",
		RequesterChat: member, ApprovedAt: time.Now(),
		Media: `{"kind":"series","title":"Severance","year":2022,"ids":{"tvdb":371980},"ref":{"service":"sonarr","id":"7"}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	tracker.New(h.cfg, h.requests, h.svc, h.svc.log).Tick(ctx)
	h.waitState(t, r.ID, request.Ready)
}
