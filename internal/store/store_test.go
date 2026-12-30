package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestActionsExpireAndSurviveReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, err := s.SaveAction(ctx, Action{Action: "pick", Value: "v", UserID: 7, Expires: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(id) > 60 {
		t.Errorf("id %q does not fit callback data", id)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := s.Action(ctx, id)
	if err != nil || a.Value != "v" || a.UserID != 7 {
		t.Fatalf("%+v, %v", a, err)
	}
	s.SetClock(func() time.Time { return now.Add(2 * time.Hour) })
	if _, err := s.Action(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired: %v", err)
	}
}
