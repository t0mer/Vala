package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/internal/tracker"
	"github.com/t0mer/vala/test/fakearr"
	"github.com/t0mer/vala/test/fakeclaude"
)

// managed puts Severance in Sonarr with season 1 complete and 2 and 3 missing.
func (h *harness) managed() *fakearr.Item {
	item := &fakearr.Item{Title: h.arr.Catalog[2], ID: 7, Seasons: []arr.Season{
		{Season: 0, Aired: 4}, {Season: 1, OnDisk: 2, Aired: 2, Monitored: true}, {Season: 2, Aired: 3}, {Season: 3, Aired: 3},
	}}
	h.arr.Lock(func() { h.arr.Items = []*fakearr.Item{item} })
	return item
}

// forceState writes a state directly, as a crash would leave it.
func (h *harness) forceState(t *testing.T, id int64, state, step string) {
	t.Helper()
	if _, err := h.requests.Store().Update(context.Background(), id, []string{request.AwaitingApproval},
		func(r *store.Request) (store.Change, error) {
			r.State, r.Step = state, step
			return store.Change{}, nil
		}); err != nil {
		t.Fatal(err)
	}
}

func TestOneMissingSeason(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.cfg.LabelsShows = []string{"shows"}
	item := h.managed()
	h.tg.Push(message(member, member, "/show Severance"))
	card := h.to(t, "600", 1, "sendMessage")
	for _, want := range []string{"Get season 2", "Get season 3", "Get everything missing"} {
		if !strings.Contains(card.Params["reply_markup"], want) {
			t.Fatalf("no %q in %s", want, card.Params["reply_markup"])
		}
	}
	h.press(member, member, find(t, card, "Get season 2"), card.MessageID)
	approval := h.to(t, "500", 1, "sendMessage")
	if !strings.Contains(approval.Params["text"], "Seasons wanted: 2") {
		t.Errorf("%q", approval.Params["text"])
	}
	// The series keeps its label.
	if strings.Contains(approval.Params["reply_markup"], `"shows"`) {
		t.Error("label buttons on an existing series")
	}
	h.press(approver, approver, find(t, approval, "Approve"), approval.MessageID)
	h.waitState(t, 1, request.Searching)

	if n := len(h.arr.Applied("add_media")); n != 0 {
		t.Errorf("%d adds", n)
	}
	for _, tool := range []string{"set_monitoring", "trigger_search"} {
		calls := h.arr.Applied(tool)
		if len(calls) != 1 || calls[0].Args["season"] != float64(2) {
			t.Errorf("%s: %+v", tool, calls)
		}
	}

	// Ready when season 2 is complete, whatever season 3 does.
	h.arr.Lock(func() { item.Seasons[2].OnDisk = 3 })
	tracker.New(h.cfg, h.requests, h.svc, h.svc.log).Tick(ctx)
	h.waitState(t, 1, request.Ready)
}

func TestFailedSearchIsReportedAndRetryContinues(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.managed()
	h.tg.Push(message(member, member, "/show Severance"))
	card := h.to(t, "600", 1, "sendMessage")
	h.arr.Lock(func() { h.arr.FailTool["trigger_search"] = "the indexer is down" })
	h.press(member, member, find(t, card, "Get everything missing"), card.MessageID)
	approval := h.to(t, "500", 1, "sendMessage")
	h.press(approver, approver, find(t, approval, "Approve"), approval.MessageID)
	h.waitState(t, 1, request.Failed)
	r, _ := h.requests.Store().Request(ctx, 1)
	if !strings.Contains(r.LastError, "season 2: monitored, but the search was not started") {
		t.Errorf("%q", r.LastError)
	}

	h.arr.Lock(func() { delete(h.arr.FailTool, "trigger_search") })
	if _, err := h.requests.Retry(ctx, 1, approver); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, 1, request.Searching)
	seasons := func(tool string) (out []any) {
		for _, c := range h.arr.Applied(tool) {
			out = append(out, c.Args["season"])
		}
		return out
	}
	// Season 2 was monitored once; its search and all of season 3 followed.
	if m, s := seasons("set_monitoring"), seasons("trigger_search"); len(m) != 2 || len(s) != 2 || m[0] != float64(2) || m[1] != float64(3) {
		t.Errorf("monitored %v, searched %v", m, s)
	}
}

func TestRestartDuringSeasonsWaitsForRetry(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.managed()
	h.tg.Push(message(member, member, "/show Severance"))
	card := h.to(t, "600", 1, "sendMessage")
	h.press(member, member, find(t, card, "Get season 3"), card.MessageID)
	h.waitState(t, 1, request.AwaitingApproval)
	// As a crash between the two calls would leave it.
	h.forceState(t, 1, request.Adding, "monitored:3")
	if err := h.requests.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, 1, request.Failed)
	if n := len(h.arr.Applied("trigger_search")); n != 0 {
		t.Errorf("%d searches without a press", n)
	}
}

func TestNewSeriesChoosesSeasons(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsShows = []string{"shows"}
	h.tg.Push(message(approver, approver, "/show Severance"))
	card := h.to(t, "500", 1, "sendMessage")
	for _, want := range []string{"All seasons", "Latest season only", "Future episodes only"} {
		if !strings.Contains(card.Params["reply_markup"], want) {
			t.Fatalf("no %q in %s", want, card.Params["reply_markup"])
		}
	}
	h.press(approver, approver, find(t, card, "Latest season only"), card.MessageID)
	approval := h.to(t, "500", 2, "sendMessage")
	if !strings.Contains(approval.Params["text"], "Latest season only") {
		t.Errorf("%q", approval.Params["text"])
	}
	h.press(approver, approver, find(t, approval, "Approve"), approval.MessageID)
	h.waitState(t, 1, request.Searching)
	adds := h.arr.Applied("add_media")
	if len(adds) != 1 || adds[0].Args["monitor"] != "lastSeason" {
		t.Errorf("%+v", adds)
	}
}

func TestNamedSeasonIsTheOnlyOneOffered(t *testing.T) {
	h, f := withClaude(t)
	h.managed()
	f.Answer = fakeclaude.Say(map[string]any{"kind": "series", "title": "Severance", "season_scope": "specific", "season": 3})
	h.tg.Push(message(member, member, "season 3 of Severance"))
	card := h.to(t, "600", 1, "sendMessage")
	markup := card.Params["reply_markup"]
	if !strings.Contains(markup, "Get season 3") || strings.Contains(markup, "Get season 2") {
		t.Errorf("%s", markup)
	}
}
