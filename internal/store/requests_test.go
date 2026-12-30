package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	s, err := Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestUpdateIsGuardedAndRunsOnce(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	r, err := s.CreateRequest(ctx, Request{State: "awaiting_approval", Service: "radarr", ExternalID: 1, Title: "A", Lang: "en", Media: "{}", Season: -1})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			_, err := s.Update(ctx, r.ID, []string{"awaiting_approval"}, func(r *Request) (Change, error) {
				r.State, r.Label, r.ApprovedAt = "adding", "movies", s.Now()
				return Change{Notices: []Notice{{Key: "k", ChatID: 1, Payload: "{}"}}}, nil
			})
			switch {
			case err == nil:
				mu.Lock()
				won++
				mu.Unlock()
			case !errors.Is(err, ErrState):
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d transitions, want 1", won)
	}
	got, err := s.Request(ctx, r.ID)
	if err != nil || got.State != "adding" || got.Label != "movies" || got.ApprovedAt.IsZero() || got.Title != "A" || got.Season != -1 {
		t.Fatalf("%+v, %v", got, err)
	}
	due, err := s.Due(ctx, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("%+v, %v", due, err)
	}
}

func TestOneActiveRequestPerTitle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	base := Request{Service: "radarr", ExternalID: 1, Title: "A", Lang: "en", Media: "{}", State: "awaiting_approval"}
	if _, err := s.CreateRequest(ctx, base); err != nil {
		t.Fatal(err)
	}
	draft := base
	draft.State = "draft"
	r, err := s.CreateRequest(ctx, draft)
	if err != nil {
		t.Fatal("drafts are not active:", err)
	}
	_, err = s.Update(ctx, r.ID, []string{"draft"}, func(r *Request) (Change, error) {
		r.State = "awaiting_approval"
		return Change{}, nil
	})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("got %v", err)
	}
	other := base
	other.Scope = "s2"
	if _, err := s.CreateRequest(ctx, other); err != nil {
		t.Errorf("another season is another request: %v", err)
	}
}

func TestOutboxCleanupAndCounters(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	if err := s.Enqueue(ctx, Notice{Key: "a", ChatID: 1, Payload: "1"}, Notice{Key: "a", ChatID: 1, Payload: "2"}); err != nil {
		t.Fatal(err)
	}
	due, _ := s.Due(ctx, 10)
	if len(due) != 1 || due[0].Payload != "1" {
		t.Fatalf("a key is queued once: %+v", due)
	}
	if err := s.Retry(ctx, "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if due, _ = s.Due(ctx, 10); len(due) != 0 {
		t.Fatal("put off")
	}
	now = now.Add(2 * time.Minute)
	if due, _ = s.Due(ctx, 10); len(due) != 1 || due[0].Attempts != 1 {
		t.Fatalf("%+v", due)
	}
	if err := s.Sent(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if due, _ = s.Due(ctx, 10); len(due) != 0 {
		t.Fatal("sent")
	}

	r, err := s.CreateRequest(ctx, Request{State: "ready", Title: "A", Lang: "en", Media: "{}", ClosedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(181 * 24 * time.Hour)
	if err := s.Cleanup(ctx, 180*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Request(ctx, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("kept too long: %v", err)
	}
	for want := 1; want <= 3; want++ {
		if n, err := s.Count(ctx, "llm"); err != nil || n != want {
			t.Fatalf("%d, %v", n, err)
		}
	}
}
