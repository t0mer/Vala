package request

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/test/fakearr"
)

const boss int64 = 500

type fixture struct {
	fake *fakearr.Server
	svc  *Service
	db   *store.Store
	cfg  *config.Config
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f, catalog := catalog(t)
	db, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := &config.Config{
		ApproverChatID: boss, LabelsMovies: []string{"movies", "kids-movies"}, LabelsShows: []string{"shows"},
		RequestExpiry: 72 * time.Hour, DefaultLanguage: "en", MinFreeGB: 50,
	}
	return &fixture{fake: f, db: db, cfg: cfg, svc: NewService(cfg, db, catalog, slog.New(slog.DiscardHandler))}
}

func dune() Media {
	return Media{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 438631}}
}

// waiting creates a request that waits for approval with a label chosen.
func (f *fixture) waiting(t *testing.T) store.Request {
	t.Helper()
	ctx := context.Background()
	draft, err := f.svc.Draft(ctx, dune(), OpAdd, Requester{ChatID: 1, UserID: 1, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Submit(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.SetLabel(ctx, res.Request.ID, "movies")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// crash leaves a request as a process that died while adding would.
func (f *fixture) crash(t *testing.T, id int64) {
	t.Helper()
	_, err := f.db.Update(context.Background(), id, []string{AwaitingApproval}, func(r *store.Request) (store.Change, error) {
		r.State, r.ApprovedAt = Adding, f.db.Now()
		return store.Change{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) get(t *testing.T, id int64) store.Request {
	t.Helper()
	r, err := f.db.Request(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRestartBeforeTheAddAsksAgain(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	f.crash(t, r.ID)

	// While arr-mcp is down nothing changes.
	f.fake.Lock(func() { f.fake.Down = true })
	if err := f.svc.Recover(ctx); err == nil {
		t.Error("want an error")
	}
	if s := f.get(t, r.ID).State; s != Adding {
		t.Fatalf("state %s", s)
	}
	f.fake.Lock(func() { f.fake.Down = false })
	if err := f.svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if s := f.get(t, r.ID).State; s != AwaitingApproval {
		t.Fatalf("state %s", s)
	}
	if n := len(f.fake.Calls("add_media")); n != 0 {
		t.Fatalf("a restart added by itself: %d calls", n)
	}
}

func TestRestartAfterTheAddDoesNotAddAgain(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	f.crash(t, r.ID)
	f.fake.Lock(func() {
		f.fake.Items = []*fakearr.Item{{Title: f.fake.Catalog[0], ID: 42, Monitored: true}}
	})
	if err := f.svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, r.ID)
	if got.State != Searching || got.ItemID != "42" {
		t.Fatalf("%s %s", got.State, got.ItemID)
	}
	if n := len(f.fake.Calls("add_media")); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

func TestLostAnswerIsNotAddedTwice(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	f.fake.Lock(func() { f.fake.LoseAnswer = "add_media" })
	got, err := f.svc.Approve(ctx, r.ID, boss)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Searching || got.ItemID == "" || len(f.fake.Items) != 1 {
		t.Fatalf("%+v items %d", got, len(f.fake.Items))
	}
}

func TestAlreadyThereCountsAsAdded(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	f.fake.Lock(func() { f.fake.Items = []*fakearr.Item{{Title: f.fake.Catalog[0], ID: 9}} })
	got, err := f.svc.Approve(ctx, r.ID, boss)
	if err != nil || got.State != Searching || got.ItemID != "9" {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestSearchAgainNeedsApproval(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	item := &fakearr.Item{Title: f.fake.Catalog[0], ID: 9, Monitored: true}
	f.fake.Lock(func() { f.fake.Items = []*fakearr.Item{item} })
	m := dune()
	m.Ref = &arr.Ref{Service: arr.Radarr, ID: "9"}
	draft, err := f.svc.Draft(ctx, m, OpSearch, Requester{ChatID: 1, UserID: 1, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Submit(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.fake.Calls("trigger_search")) != 0 {
		t.Fatal("searched before approval")
	}
	got, err := f.svc.Approve(ctx, res.Request.ID, boss)
	if err != nil || got.State != Searching {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(f.fake.Applied("trigger_search")) != 1 || len(f.fake.Calls("add_media")) != 0 {
		t.Error("want one search and no add")
	}
}

func TestApprovalRefusals(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)

	if _, err := f.svc.Approve(ctx, r.ID, 1); err == nil {
		t.Error("only the approver")
	}
	if _, err := f.svc.Retry(ctx, r.ID, boss); !errors.Is(err, store.ErrState) {
		t.Errorf("retry is for failures: %v", err)
	}
	if _, err := f.svc.Retry(ctx, r.ID, 1); err == nil {
		t.Error("only the approver retries")
	}
	if _, err := f.svc.Decline(ctx, r.ID, 1, ""); err == nil {
		t.Error("only the approver declines")
	}
	if _, err := f.svc.SetLabel(ctx, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Approve(ctx, r.ID, boss); !errors.Is(err, ErrNoLabel) {
		t.Errorf("%v", err)
	}
	if _, err := f.svc.SetLabel(ctx, r.ID, "movies"); err != nil {
		t.Fatal(err)
	}
	f.cfg.QualityProfileMovies = "4K"
	if _, err := f.svc.Approve(ctx, r.ID, boss); !errors.Is(err, ErrSetup) {
		t.Errorf("%v", err)
	}
	f.cfg.QualityProfileMovies = ""
	f.fake.Lock(func() { f.fake.Down = true })
	if _, err := f.svc.Approve(ctx, r.ID, boss); !errors.Is(err, arr.ErrUnavailable) {
		t.Errorf("%v", err)
	}
	if s := f.get(t, r.ID).State; s != AwaitingApproval {
		t.Fatalf("a refused approval leaves the request waiting: %s", s)
	}
}

func TestFailureCanBeGivenUp(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	f.fake.Lock(func() { f.fake.FailTool["add_media"] = "radarr said <<untrusted:radarr.error>>no<</>>" })
	got, err := f.svc.Approve(ctx, r.ID, boss)
	if err == nil || got.State != Failed || got.LastError != "radarr said no" || got.Failures != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	got, err = f.svc.Decline(ctx, r.ID, boss, "")
	if err != nil || got.State != Declined || got.ClosedAt.IsZero() {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestCancelTellsWatchers(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	r := f.waiting(t)
	draft, _ := f.svc.Draft(ctx, dune(), OpAdd, Requester{ChatID: 2, UserID: 2, Lang: "he"})
	res, err := f.svc.Submit(ctx, draft.ID)
	if err != nil || !res.Watching || res.Request.ID != r.ID {
		t.Fatalf("%+v, %v", res, err)
	}
	if _, err := f.svc.Cancel(ctx, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	due, err := f.db.Due(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var told bool
	for _, n := range due {
		told = told || (n.ChatID == 2 && strings.Contains(n.Payload, "request_cancelled"))
	}
	if !told {
		t.Errorf("%+v", due)
	}
}

func TestDraftsExpireQuietly(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	draft, err := f.svc.Draft(ctx, dune(), OpAdd, Requester{ChatID: 1, UserID: 1, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(25 * time.Hour)
	f.db.SetClock(func() time.Time { return later })
	if err := f.svc.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	if s := f.get(t, draft.ID).State; s != Expired {
		t.Errorf("%s", s)
	}
	if due, _ := f.db.Due(ctx, 10); len(due) != 0 {
		t.Errorf("%+v", due)
	}
}

func TestVerifyAndTargets(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	if problems, err := f.svc.Verify(ctx); err != nil || len(problems) != 0 {
		t.Fatalf("%v, %v", problems, err)
	}

	big, small := int64(100<<30), int64(1<<30)
	f.fake.Lock(func() {
		f.fake.Options[arr.Radarr] = arr.Instance{
			Instance:        arr.Radarr,
			QualityProfiles: []arr.Profile{{ID: 1, Name: "SD"}, {ID: 4, Name: "HD-1080p"}},
			RootFolders:     []arr.RootFolder{{Path: "/movies", FreeBytes: &big}, {Path: "/kids/", FreeBytes: &small}},
			Tags:            []string{"Movies"},
		}
	})
	problems, err := f.svc.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{`no tag "kids-movies"`, "QUALITY_PROFILE_MOVIES", "ROOT_FOLDER_MOVIES"} {
		if !strings.Contains(all, want) {
			t.Errorf("lacks %q:\n%s", want, all)
		}
	}

	f.cfg.QualityProfileMovies, f.cfg.RootFolderMovies = "4", "/movies"
	f.cfg.LabelRootFolders = map[string]string{"kids-movies": "/kids"}
	target, err := f.svc.Target(ctx, arr.Movie, "kids-movies")
	if err != nil || target.Profile != "HD-1080p" || target.Root != "/kids/" || *target.FreeBytes != small {
		t.Fatalf("%+v, %v", target, err)
	}
	if target, _ = f.svc.Target(ctx, arr.Movie, "movies"); target.Root != "/movies" || len(target.Labels) != 1 || len(target.Missing) != 1 {
		t.Fatalf("%+v", target)
	}
	f.cfg.LabelRootFolders["movies"] = "/elsewhere"
	if target, _ = f.svc.Target(ctx, arr.Movie, "movies"); len(target.Problems) != 1 || !strings.Contains(target.Problems[0], "LABEL_ROOT_FOLDERS") {
		t.Fatalf("%+v", target)
	}
	f.fake.Lock(func() { f.fake.Degraded = []string{arr.Radarr} })
	if _, err := f.svc.Target(ctx, arr.Movie, ""); !errors.Is(err, ErrDegraded) {
		t.Errorf("%v", err)
	}
}
