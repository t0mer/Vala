package request

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/store"
)

// These are the changes the tracker makes. Each is safe to repeat: a change
// that no longer applies returns store.ErrState, and a message is queued once.

// Observed is what a look at the queue and history found out that is worth
// remembering between looks.
type Observed struct {
	CheckedNow bool
	Grabbed    bool
	// Stuck says whether the import is blocked right now.
	Stuck    bool
	Failures int
}

// Observe records what was seen. It returns the request with stuck_since set
// when the import is blocked.
func (s *Service) Observe(ctx context.Context, id int64, o Observed) (store.Request, error) {
	return s.store.Update(ctx, id, Followed, func(r *store.Request) (store.Change, error) {
		now := s.store.Now()
		if o.CheckedNow {
			r.CheckedAt = now
			r.Failures = max(r.Failures, o.Failures)
		}
		if o.Grabbed && r.GrabbedAt.IsZero() {
			r.GrabbedAt = now
		}
		switch {
		case !o.Stuck:
			r.StuckSince = time.Time{}
		case r.StuckSince.IsZero():
			r.StuckSince = now
		}
		return store.Change{}, nil
	})
}

// Downloading records that the title is in the queue.
func (s *Service) Downloading(ctx context.Context, id int64) (store.Request, error) {
	return s.move(ctx, id, Fetching, func(r *store.Request) store.Change {
		if r.GrabbedAt.IsZero() {
			r.GrabbedAt = s.store.Now()
		}
		return store.Change{}
	})
}

// Dropped records that a download left the queue without being imported; the
// *arr looks again by itself.
func (s *Service) Dropped(ctx context.Context, id int64) (store.Request, error) {
	return s.moveFrom(ctx, id, []string{Fetching, Stuck}, Searching, nil)
}

// Blocked marks an import as stuck and tells the approver why.
func (s *Service) Blocked(ctx context.Context, id int64, why string) (store.Request, error) {
	return s.move(ctx, id, Stuck, func(r *store.Request) store.Change {
		return store.Change{Notices: []store.Notice{
			s.text(*r, fmt.Sprintf("stuck:%d", r.StuckSince.Unix()), s.cfg.ApproverChatID, s.cfg.DefaultLanguage, "import_stuck", map[string]string{"why": why}),
		}}
	})
}

// NotFoundYet tells the requester, once, that nothing has been grabbed. A title
// that is not out yet is said to be so.
func (s *Service) NotFoundYet(ctx context.Context, id int64, released bool) (store.Request, error) {
	return s.moveFrom(ctx, id, []string{Searching}, NotFound, func(r *store.Request) store.Change {
		key := "still_searching"
		if !released {
			key = "not_released"
		}
		return store.Change{Notices: []store.Notice{s.text(*r, "notfound", r.RequesterChat, r.Lang, key, nil)}}
	})
}

// TellApprover queues a message about a request, once per event.
func (s *Service) TellApprover(ctx context.Context, r store.Request, event, key string, args map[string]string) error {
	return s.store.Enqueue(ctx, s.text(r, event, s.cfg.ApproverChatID, s.cfg.DefaultLanguage, key, args))
}

// Tell queues a message to the approver that is not about one request.
func (s *Service) Tell(ctx context.Context, key, text string) error {
	return s.store.Enqueue(ctx, s.notice(key, s.cfg.ApproverChatID, Notice{Type: NoticeText, Key: text}))
}

// announce queues a poster message for the requester and every watcher.
func (s *Service) announce(r store.Request, audience []store.Watcher, event, key, detail string) []store.Notice {
	var out []store.Notice
	for _, w := range audience {
		out = append(out, s.notice(fmt.Sprintf("req:%d:%s:%d", r.ID, event, w.ChatID), w.ChatID, Notice{
			Type: NoticeText, RequestID: r.ID, Key: key, Lang: w.Lang, Card: true,
			Args: map[string]string{"title": titleWithYear(r), "detail": detail},
		}))
	}
	return out
}

// FirstEpisode announces that a series has begun to arrive.
func (s *Service) FirstEpisode(ctx context.Context, r store.Request) error {
	audience, err := s.audience(ctx, r)
	if err != nil {
		return err
	}
	return s.store.Enqueue(ctx, s.announce(r, audience, "first", "first_episode", "")...)
}

// MarkReady closes a request and tells everyone who wanted the title. detail is
// the quality and size, when known.
func (s *Service) MarkReady(ctx context.Context, id int64, detail string) (store.Request, error) {
	before, err := s.store.Request(ctx, id)
	if err != nil {
		return before, err
	}
	audience, err := s.audience(ctx, before)
	if err != nil {
		return before, err
	}
	key := "ready"
	if before.Kind == arr.Series {
		key = "ready_series"
		if before.Operation == OpAdd && before.Scope == ScopeFuture {
			key = "first_episode"
		}
	}
	return s.move(ctx, id, Ready, func(r *store.Request) store.Change {
		notices := s.announce(*r, audience, "ready", key, detail)
		return store.Change{Notices: append(notices, s.card(*r, "ready"))}
	})
}

// StopTracking gives up on a request that has run too long.
func (s *Service) StopTracking(ctx context.Context, id int64, days int) (store.Request, error) {
	before, err := s.store.Request(ctx, id)
	if err != nil {
		return before, err
	}
	audience, err := s.audience(ctx, before)
	if err != nil {
		return before, err
	}
	return s.move(ctx, id, Expired, func(r *store.Request) store.Change {
		change := store.Change{Notices: []store.Notice{s.card(*r, "stopped")}}
		for _, w := range audience {
			change.Notices = append(change.Notices, s.text(*r, "stopped", w.ChatID, w.Lang, "stopped_tracking", map[string]string{"days": strconv.Itoa(days)}))
		}
		return change
	})
}
