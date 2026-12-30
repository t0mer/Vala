// Package tracker follows downloads and tells people how they are going.
// arr-mcp cannot push events, so it polls, and only while requests are active.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

const (
	pollEvery    = 60 * time.Second
	slowCheck    = 15 * time.Minute
	notFoundWait = 24 * time.Hour
	stuckAfter   = 15 * time.Minute
	failureLimit = 3
	trackDays    = 30
	downBackoff  = 5 * time.Minute
	downReport   = 15 * time.Minute
)

// View is what a progress message shows.
type View struct {
	Progress arr.Progress
	// Ready and Total count a series' episodes; Total is zero for films.
	Ready, Total int
}

// Update is the progress of one request.
type Update struct {
	Request store.Request
	View    View
}

// Screen is where progress is shown. Its methods never fail: a message that
// cannot be updated is not a reason to stop tracking.
type Screen interface {
	// Progress takes every downloading request at once, so that the screen
	// can choose what to redraw first.
	Progress(ctx context.Context, updates []Update)
	Finished(ctx context.Context, r store.Request)
}

// Tracker polls arr-mcp for the requests in progress.
type Tracker struct {
	cfg      *config.Config
	requests *request.Service
	screen   Screen
	log      *slog.Logger

	// downSince is when arr-mcp stopped answering, and reported whether the
	// approver was told.
	downSince time.Time
	reported  bool
	wait      time.Duration
	episodes  map[int64][2]int
	updates   []Update
}

// New returns a Tracker.
func New(cfg *config.Config, requests *request.Service, screen Screen, log *slog.Logger) *Tracker {
	return &Tracker{cfg: cfg, requests: requests, screen: screen, log: log, episodes: map[int64][2]int{}}
}

// Run polls until ctx ends.
func (t *Tracker) Run(ctx context.Context) {
	for {
		next := t.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (t *Tracker) now() time.Time { return t.requests.Store().Now() }

// Tick looks once at every followed request and returns how long to wait.
func (t *Tracker) Tick(ctx context.Context) time.Duration {
	list, err := t.requests.Store().InStates(ctx, request.Followed...)
	if err != nil {
		t.log.Error("listing requests", "error", err)
		return pollEvery
	}
	if len(list) == 0 {
		// Nothing to ask about, so arr-mcp is left alone.
		t.downSince, t.reported, t.wait = time.Time{}, false, 0
		return t.interval(false)
	}

	queue, err := t.requests.Catalog().Arr.Queue(ctx, true)
	if err != nil {
		return t.down(ctx, err)
	}
	t.up(ctx)

	downloading := false
	t.updates = t.updates[:0]
	for _, r := range list {
		if ctx.Err() != nil {
			break
		}
		if request.Degraded(queue.Degraded, r.Where()) {
			// An empty queue from a service that did not answer says nothing.
			continue
		}
		inQueue, err := t.follow(ctx, r, queue.Items)
		if err != nil && !errors.Is(err, store.ErrState) {
			t.log.Warn("following a request", "request", r.ID, "error", err)
		}
		downloading = downloading || inQueue
	}
	if len(t.updates) > 0 {
		t.screen.Progress(ctx, t.updates)
	}
	return t.interval(downloading)
}

func (t *Tracker) interval(downloading bool) time.Duration {
	if downloading && t.cfg.ProgressInterval > 0 {
		return t.cfg.ProgressInterval
	}
	return pollEvery
}

// down backs off while arr-mcp does not answer and tells the approver once.
func (t *Tracker) down(ctx context.Context, cause error) time.Duration {
	now := t.now()
	if t.downSince.IsZero() {
		t.downSince, t.wait = now, pollEvery
		t.log.Warn("arr-mcp did not answer", "error", cause)
	} else {
		t.wait = min(t.wait*2, downBackoff)
	}
	if !t.reported && now.Sub(t.downSince) >= downReport {
		if err := t.tell(ctx, "arr:down:"+strconv.FormatInt(t.downSince.Unix(), 10), "arr_down_report"); err != nil {
			t.log.Error("queueing a notice", "error", err)
		} else {
			t.reported = true
		}
	}
	return t.wait
}

func (t *Tracker) up(ctx context.Context) {
	if t.reported {
		if err := t.tell(ctx, "arr:up:"+strconv.FormatInt(t.downSince.Unix(), 10), "arr_up_report"); err != nil {
			t.log.Error("queueing a notice", "error", err)
			return
		}
	}
	t.downSince, t.reported, t.wait = time.Time{}, false, 0
}

func (t *Tracker) tell(ctx context.Context, key, text string) error {
	return t.requests.Tell(ctx, key, text)
}

func blocked(rows []arr.QueueItem) (string, bool) {
	for _, row := range rows {
		state := strings.ToLower(row.ImportState)
		if state == "importblocked" || (state == "importpending" && len(row.StatusMessages) > 0) {
			return strings.Join(row.StatusMessages, "; "), true
		}
	}
	return "", false
}

func (t *Tracker) follow(ctx context.Context, r store.Request, queue []arr.QueueItem) (bool, error) {
	now := t.now()
	if now.Sub(r.ApprovedAt) > trackDays*24*time.Hour {
		done, err := t.requests.StopTracking(ctx, r.ID, trackDays)
		if err == nil {
			t.screen.Finished(ctx, done)
		}
		return false, err
	}

	var rows []arr.QueueItem
	for _, row := range queue {
		if row.Service == r.Where() && row.MediaID == r.ItemID {
			rows = append(rows, row)
		}
	}
	progress, inQueue := arr.Summarize(queue, r.Where(), r.ItemID)
	why, stuck := blocked(rows)
	left := !inQueue && (r.State == request.Fetching || (r.State == request.Stuck && !r.GrabbedAt.IsZero()))
	arrived := inQueue && r.State != request.Fetching && r.State != request.Stuck

	// History is read when something changed, and otherwise every minute, or
	// every quarter of an hour once nothing has been grabbed for a day.
	every := pollEvery
	if r.GrabbedAt.IsZero() && now.Sub(r.ApprovedAt) >= notFoundWait {
		every = slowCheck
	}
	due := left || arrived || r.CheckedAt.IsZero() || now.Sub(r.CheckedAt) >= every

	seen := request.Observed{Stuck: stuck, Grabbed: inQueue}
	var history []arr.HistoryEntry
	if due {
		res, err := t.requests.Catalog().Arr.History(ctx, arr.Ref{Service: r.Where(), ID: r.ItemID}, r.ApprovedAt)
		if err != nil {
			return inQueue, err
		}
		seen.CheckedNow = true
		for _, e := range res.Items {
			// since is a whole day, so older events come back too.
			if e.At.Before(r.ApprovedAt) {
				continue
			}
			history = append(history, e)
			switch e.Event {
			case arr.EventGrabbed, arr.EventImported:
				seen.Grabbed = true
			case arr.EventFailed:
				seen.Failures++
			}
		}
	}
	r, err := t.requests.Observe(ctx, r.ID, seen)
	if err != nil {
		return inQueue, err
	}
	if r.Failures >= failureLimit {
		if err := t.requests.TellApprover(ctx, r, "failures", "download_failing", map[string]string{"count": strconv.Itoa(r.Failures)}); err != nil {
			return inQueue, err
		}
	}
	t.checkLabel(ctx, r, rows, queue)

	if due {
		done, err := t.finished(ctx, &r, history, inQueue)
		if err != nil || done {
			return inQueue, err
		}
	}

	switch {
	case stuck && now.Sub(r.StuckSince) >= stuckAfter && r.State != request.Stuck:
		if d, err := t.requests.Catalog().Arr.Diagnose(ctx, arr.Ref{Service: r.Where(), ID: r.ItemID}); err == nil && d.Verdict.Summary != "" {
			why = strings.TrimSpace(why + "\n" + d.Verdict.Summary)
		}
		r, err = t.requests.Blocked(ctx, r.ID, clip(why, 600))
	case inQueue && r.State != request.Fetching && (!stuck || r.State != request.Stuck):
		r, err = t.requests.Downloading(ctx, r.ID)
	case left:
		r, err = t.requests.Dropped(ctx, r.ID)
	case r.State == request.Searching && r.GrabbedAt.IsZero() && now.Sub(r.ApprovedAt) >= notFoundWait:
		released, relErr := t.released(ctx, r)
		if relErr != nil {
			return inQueue, relErr
		}
		r, err = t.requests.NotFoundYet(ctx, r.ID, released)
	}
	if err != nil {
		return inQueue, err
	}

	if inQueue {
		view := View{Progress: progress}
		if counts, ok := t.episodes[r.ID]; ok && progress.Downloads > 1 {
			view.Ready, view.Total = counts[0], counts[1]
		}
		t.updates = append(t.updates, Update{Request: r, View: view})
	}
	return inQueue, nil
}

func clip(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// finished closes the request when the title has been imported. Leaving the
// queue does not mean finished.
func (t *Tracker) finished(ctx context.Context, r *store.Request, history []arr.HistoryEntry, inQueue bool) (bool, error) {
	imported := slices.IndexFunc(history, func(e arr.HistoryEntry) bool { return e.Event == arr.EventImported })

	if r.Kind == arr.Movie {
		details, err := t.requests.Catalog().Arr.Details(ctx, arr.Ref{Service: r.Where(), ID: r.ItemID})
		if err != nil {
			return false, err
		}
		// A new search for a file that is already there waits for an import.
		if imported < 0 && (!details.HasFile || (r.Operation == request.OpSearch && inQueue)) {
			return false, nil
		}
		var parts []string
		quality := details.Quality
		if quality == "" && imported >= 0 {
			quality = history[imported].Quality
		}
		if quality != "" {
			parts = append(parts, quality)
		}
		if details.SizeBytes > 0 {
			parts = append(parts, fmt.Sprintf("%.1f GB", float64(details.SizeBytes)/(1<<30)))
		}
		return t.ready(ctx, r.ID, strings.Join(parts, " · "))
	}

	// For a series what was asked for must be complete.
	onDisk, aired, err := t.counts(ctx, *r)
	if err != nil {
		return false, err
	}
	t.episodes[r.ID] = [2]int{onDisk, aired}
	// Only future episodes were asked for: the first one is all there is to say.
	if r.Scope == request.ScopeFuture && r.Operation == request.OpAdd {
		if imported < 0 {
			return false, nil
		}
		return t.ready(ctx, r.ID, "")
	}
	if aired > 0 && onDisk >= aired && !inQueue {
		return t.ready(ctx, r.ID, "")
	}
	if imported >= 0 {
		return false, t.requests.FirstEpisode(ctx, *r)
	}
	return false, nil
}

// counts returns the episodes on disk and aired in the requested seasons.
func (t *Tracker) counts(ctx context.Context, r store.Request) (onDisk, aired int, err error) {
	m, err := request.MediaOf(r)
	if err != nil {
		return 0, 0, err
	}
	// The request's own instance, whatever the title's card pointed at.
	m.Ref = &arr.Ref{Service: r.Where(), ID: r.ItemID}
	seasons, err := t.requests.Catalog().Seasons(ctx, &m)
	if err != nil {
		return 0, 0, err
	}
	wanted := request.SeasonsOf(r)
	latest := 0
	for _, s := range seasons {
		// An announced season with nothing aired is not the latest yet.
		if s.Aired > 0 {
			latest = max(latest, s.Season)
		}
	}
	for _, s := range seasons {
		switch {
		case len(wanted) > 0 && !slices.Contains(wanted, s.Season):
		case len(wanted) == 0 && s.Season == 0:
		case r.Scope == request.ScopeLatest && s.Season != latest:
		default:
			onDisk += s.OnDisk
			aired += s.Aired
		}
	}
	return onDisk, aired, nil
}

func (t *Tracker) ready(ctx context.Context, id int64, detail string) (bool, error) {
	r, err := t.requests.MarkReady(ctx, id, detail)
	if err != nil {
		return false, err
	}
	delete(t.episodes, id)
	t.screen.Finished(ctx, r)
	return true, nil
}

// released reports whether the title is out. The calendar lists what is still
// to come; it has no ids, so films are matched by name.
func (t *Tracker) released(ctx context.Context, r store.Request) (bool, error) {
	if r.Kind == arr.Series {
		// Only episodes still to come were asked for.
		if r.Scope == request.ScopeFuture && r.Operation == request.OpAdd {
			return false, nil
		}
		_, aired, err := t.counts(ctx, r)
		return aired > 0, err
	}
	calendar, err := t.requests.Catalog().Arr.Calendar(ctx, 365)
	if err != nil {
		return false, err
	}
	now := t.now()
	coming := slices.ContainsFunc(calendar.Items, func(c arr.CalendarItem) bool {
		return c.Service == r.Where() && strings.EqualFold(c.Title, r.Title) && c.Date.After(now)
	})
	return !coming && r.Year <= now.Year(), nil
}

// checkLabel warns when Deluge filed a download under another label. arr-mcp
// does not show download client settings, so this is all that can be checked.
func (t *Tracker) checkLabel(ctx context.Context, r store.Request, rows, queue []arr.QueueItem) {
	if r.Label == "" || r.Operation != request.OpAdd {
		return
	}
	for _, row := range rows {
		for _, torrent := range queue {
			if torrent.Service == arr.Deluge && row.DownloadID != "" && strings.EqualFold(torrent.ID, row.DownloadID) &&
				torrent.Category != "" && !strings.EqualFold(torrent.Category, r.Label) {
				err := t.requests.TellApprover(ctx, r, "label", "wrong_label", map[string]string{"label": r.Label, "actual": torrent.Category})
				if err != nil {
					t.log.Error("queueing a notice", "error", err)
				}
				return
			}
		}
	}
}
