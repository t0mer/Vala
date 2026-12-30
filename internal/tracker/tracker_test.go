package tracker

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/test/fakearr"
)

const boss int64 = 500

type screen struct {
	updates  []Update
	finished []string
}

func (s *screen) Progress(_ context.Context, u []Update) { s.updates = append(s.updates, u...) }
func (s *screen) Finished(_ context.Context, r store.Request) {
	s.finished = append(s.finished, r.State)
}

type world struct {
	t      *testing.T
	fake   *fakearr.Server
	db     *store.Store
	reqs   *request.Service
	screen *screen
	tr     *Tracker
	now    time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, fake: fakearr.New(t), screen: &screen{}, now: time.Now()}
	db, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetClock(func() time.Time { return w.now })
	w.db = db
	client := arr.New(w.fake.URL, fakearr.Token)
	t.Cleanup(func() { _ = client.Close() })
	cfg := &config.Config{
		ApproverChatID: boss, LabelsMovies: []string{"movies"}, LabelsShows: []string{"shows"},
		RequestExpiry: 72 * time.Hour, DefaultLanguage: "en", ProgressInterval: 15 * time.Second,
	}
	w.reqs = request.NewService(cfg, db, request.Catalog{Arr: client}, slog.New(slog.DiscardHandler))
	w.tr = New(cfg, w.reqs, w.screen, slog.New(slog.DiscardHandler))
	w.fake.Catalog = []fakearr.Title{
		{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 1}},
		{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 2}},
	}
	return w
}

// approved makes a request that has been approved and added.
func (w *world) approved(kind, scope string) store.Request {
	w.t.Helper()
	ctx := context.Background()
	m := request.Media{Kind: kind, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 1}}
	label := "movies"
	if kind == arr.Series {
		m = request.Media{Kind: kind, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 2}}
		label = "shows"
	}
	draft, err := w.reqs.Draft(ctx, m, request.OpAdd, request.Requester{ChatID: 7, UserID: 7, Lang: "en"})
	if err != nil {
		w.t.Fatal(err)
	}
	if scope != "" {
		if _, err := w.db.Update(ctx, draft.ID, []string{request.Draft}, func(r *store.Request) (store.Change, error) {
			r.Scope = scope
			return store.Change{}, nil
		}); err != nil {
			w.t.Fatal(err)
		}
	}
	res, err := w.reqs.Submit(ctx, draft.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.reqs.SetLabel(ctx, res.Request.ID, label); err != nil {
		w.t.Fatal(err)
	}
	r, err := w.reqs.Approve(ctx, res.Request.ID, boss)
	if err != nil {
		w.t.Fatal(err)
	}
	w.sent()
	return r
}

// sent returns the queued messages as "chat:text-key" and marks them sent.
func (w *world) sent() []string {
	w.t.Helper()
	due, err := w.db.Due(context.Background(), 100)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, n := range due {
		if err := w.db.Sent(context.Background(), n.Key); err != nil {
			w.t.Fatal(err)
		}
		if _, rest, ok := strings.Cut(n.Payload, `"key":"`); ok {
			key, _, _ := strings.Cut(rest, `"`)
			out = append(out, strconv.FormatInt(n.ChatID, 10)+":"+key)
		}
	}
	return out
}

func (w *world) tick(after time.Duration) time.Duration {
	w.t.Helper()
	w.now = w.now.Add(after)
	return w.tr.Tick(context.Background())
}

func (w *world) state(id int64) string {
	w.t.Helper()
	r, err := w.db.Request(context.Background(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r.State
}

func (w *world) expect(id int64, state string, messages ...string) {
	w.t.Helper()
	if got := w.state(id); got != state {
		w.t.Errorf("state %s, want %s", got, state)
	}
	got := strings.Join(w.sent(), " ")
	if want := strings.Join(messages, " "); got != want {
		w.t.Errorf("messages %q, want %q", got, want)
	}
}

func row(service, item string) arr.QueueItem {
	return arr.QueueItem{Service: service, ID: "q1", MediaID: item, DownloadID: "ABC", Status: "downloading", SizeBytes: 100, RemainingBytes: 40}
}

func (w *world) queue(rows ...arr.QueueItem) { w.fake.Lock(func() { w.fake.Queue = rows }) }

func (w *world) event(r store.Request, kind string) {
	w.fake.Lock(func() {
		w.fake.History = append(w.fake.History, arr.HistoryEntry{Service: r.Service, MediaID: r.ItemID, At: w.now, Event: kind, DownloadID: "ABC", Quality: "Bluray-1080p"})
	})
}

func TestIdleLeavesArrAlone(t *testing.T) {
	w := newWorld(t)
	if d := w.tick(0); d != time.Minute {
		t.Errorf("%s", d)
	}
	if n := len(w.fake.Calls()); n != 0 {
		t.Errorf("%d calls with nothing to follow", n)
	}
}

func TestFilmIsReadyAfterImportNotAfterDownload(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")

	w.queue(row(arr.Radarr, r.ItemID))
	if d := w.tick(time.Second); d != 15*time.Second {
		t.Errorf("interval while downloading: %s", d)
	}
	w.expect(r.ID, request.Fetching)
	if len(w.screen.updates) != 1 || w.screen.updates[0].View.Progress.Percent() != 60 {
		t.Fatalf("%+v", w.screen.updates)
	}

	// It left the queue but nothing was imported: not ready.
	w.queue()
	w.tick(15 * time.Second)
	w.expect(r.ID, request.Searching)

	w.queue(row(arr.Radarr, r.ItemID))
	w.tick(time.Minute)
	w.queue()
	w.event(r, arr.EventImported)
	w.tick(15 * time.Second)
	w.expect(r.ID, request.Ready, "7:ready")
	if len(w.screen.finished) != 1 || w.screen.finished[0] != request.Ready {
		t.Errorf("%v", w.screen.finished)
	}
}

func TestFileOnDiskIsReadyAndWatchersAreTold(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	if err := w.db.AddWatcher(context.Background(), r.ID, store.Watcher{ChatID: 8, Lang: "he"}); err != nil {
		t.Fatal(err)
	}
	w.fake.Lock(func() { w.fake.Items[0].HasFile = true })
	w.tick(time.Minute)
	w.expect(r.ID, request.Ready, "7:ready", "8:ready")
	w.tick(time.Minute)
	w.expect(r.ID, request.Ready)
}

func TestHistoryFromBeforeTheApprovalDoesNotCount(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.fake.Lock(func() {
		w.fake.History = []arr.HistoryEntry{{Service: arr.Radarr, MediaID: r.ItemID, At: w.now.Add(-time.Hour), Event: arr.EventImported}}
	})
	w.tick(time.Minute)
	w.expect(r.ID, request.Searching)
}

func TestNotFoundSaysSoOnce(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.tick(23 * time.Hour)
	w.expect(r.ID, request.Searching)
	w.tick(2 * time.Hour)
	w.expect(r.ID, request.NotFound, "7:still_searching")

	// Checked every quarter of an hour from now on.
	before := len(w.fake.Calls("get_history"))
	w.tick(5 * time.Minute)
	if n := len(w.fake.Calls("get_history")); n != before {
		t.Errorf("history read again after 5 minutes")
	}
	w.tick(11 * time.Minute)
	if n := len(w.fake.Calls("get_history")); n != before+1 {
		t.Errorf("history not read after 15 minutes")
	}
	w.expect(r.ID, request.NotFound)

	w.tick(31 * 24 * time.Hour)
	w.expect(r.ID, request.Expired, "7:stopped_tracking")
}

func TestUnreleasedFilm(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.fake.Lock(func() {
		w.fake.Calendar = []arr.CalendarItem{{Service: arr.Radarr, Kind: arr.Movie, Title: "Dune", Date: w.now.Add(90 * 24 * time.Hour)}}
	})
	w.tick(25 * time.Hour)
	w.expect(r.ID, request.NotFound, "7:not_released")
}

func TestStuckImportAndFailuresGoToTheApprover(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	stuck := row(arr.Radarr, r.ItemID)
	stuck.RemainingBytes, stuck.ImportState, stuck.StatusMessages = 0, "importPending", []string{"No files found"}
	w.queue(stuck)
	w.tick(time.Second)
	w.expect(r.ID, request.Fetching)
	w.tick(10 * time.Minute)
	w.expect(r.ID, request.Fetching)
	w.tick(6 * time.Minute)
	w.expect(r.ID, request.Stuck, "500:import_stuck")
	w.tick(time.Minute)
	w.expect(r.ID, request.Stuck)

	w.queue(row(arr.Radarr, r.ItemID))
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching)

	for range 3 {
		w.event(r, arr.EventFailed)
	}
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching, "500:download_failing")
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching)
}

func TestWrongDelugeLabel(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.queue(row(arr.Radarr, r.ItemID), arr.QueueItem{Service: arr.Deluge, ID: "abc", Category: "tv", SizeBytes: 100, RemainingBytes: 10})
	w.tick(time.Second)
	w.expect(r.ID, request.Fetching, "500:wrong_label")
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching)
}

func TestOutageBackoffAndReports(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.fake.Lock(func() { w.fake.Down = true })
	var waits []time.Duration
	for range 5 {
		waits = append(waits, w.tick(time.Minute))
	}
	if waits[0] != time.Minute || waits[1] != 2*time.Minute || waits[4] != 5*time.Minute {
		t.Errorf("backoff: %v", waits)
	}
	w.expect(r.ID, request.Searching)
	w.tick(12 * time.Minute)
	w.expect(r.ID, request.Searching, "500:arr_down_report")
	w.tick(5 * time.Minute)
	w.expect(r.ID, request.Searching)
	w.fake.Lock(func() { w.fake.Down = false })
	w.tick(5 * time.Minute)
	w.expect(r.ID, request.Searching, "500:arr_up_report")
}

func TestDegradedServiceConcludesNothing(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Movie, "")
	w.queue(row(arr.Radarr, r.ItemID))
	w.tick(time.Second)
	w.sent()
	w.fake.Lock(func() { w.fake.Degraded = []string{arr.Radarr} })
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching)
}

func TestSeriesFirstAndAllEpisodes(t *testing.T) {
	w := newWorld(t)
	r := w.approved(arr.Series, request.ScopeAll)
	item := w.fake.Items[0]
	w.fake.Lock(func() {
		item.Seasons = []arr.Season{{Season: 0, Aired: 3}, {Season: 1, Aired: 2}, {Season: 2, Aired: 1}}
	})
	w.queue(row(arr.Sonarr, r.ItemID))
	w.tick(time.Second)
	w.expect(r.ID, request.Fetching)

	w.event(r, arr.EventImported)
	w.fake.Lock(func() { item.Seasons[1].OnDisk = 1 })
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching, "7:first_episode")
	w.tick(time.Minute)
	w.expect(r.ID, request.Fetching)

	// Specials are not waited for.
	w.fake.Lock(func() { item.Seasons[1].OnDisk, item.Seasons[2].OnDisk = 2, 1 })
	w.queue()
	w.tick(time.Minute)
	w.expect(r.ID, request.Ready, "7:ready_series")
}

func TestSeriesScopes(t *testing.T) {
	for scope, seasons := range map[string][]arr.Season{
		request.ScopeLatest: {{Season: 1, Aired: 5}, {Season: 2, Aired: 2, OnDisk: 2}},
		request.ScopeFuture: {{Season: 1, Aired: 5}},
	} {
		w := newWorld(t)
		r := w.approved(arr.Series, scope)
		w.fake.Lock(func() { w.fake.Items[0].Seasons = seasons })
		key := "7:ready_series"
		if scope == request.ScopeFuture {
			w.tick(time.Minute)
			w.expect(r.ID, request.Searching)
			w.event(r, arr.EventImported)
			key = "7:first_episode"
		}
		w.tick(time.Minute)
		w.expect(r.ID, request.Ready, key)
	}
}
