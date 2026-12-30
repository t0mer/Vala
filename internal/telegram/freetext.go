package telegram

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/intent"
	"github.com/t0mer/vala/internal/request"
)

// Understander says what a message means.
type Understander interface {
	Parse(ctx context.Context, earlier []string, message string) (intent.Result, error)
}

const (
	historyLength = 3
	historyAge    = 10 * time.Minute
	llmCounter    = "llm"
)

// recall keeps each chat's last few messages, in memory only, and counts free
// text for the hourly limit.
type recall struct {
	mu    sync.Mutex
	now   func() time.Time
	said  map[int64][]utterance
	hours map[int64][]time.Time
}

type utterance struct {
	text string
	at   time.Time
}

func newRecall(now func() time.Time) *recall {
	return &recall{now: now, said: map[int64][]utterance{}, hours: map[int64][]time.Time{}}
}

// allow counts a message against the chat's hourly limit.
func (r *recall) allow(chatID int64, limit int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	recent := slices.DeleteFunc(r.hours[chatID], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(recent) >= limit {
		r.hours[chatID] = recent
		return false
	}
	r.hours[chatID] = append(recent, now)
	return true
}

// swap returns the chat's recent messages and remembers text.
func (r *recall) swap(chatID int64, text string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	recent := slices.DeleteFunc(r.said[chatID], func(u utterance) bool { return now.Sub(u.at) > historyAge })
	earlier := make([]string, len(recent))
	for i, u := range recent {
		earlier[i] = u.text
	}
	recent = append(recent, utterance{text, now})
	r.said[chatID] = recent[max(0, len(recent)-historyLength):]
	return earlier
}

// freeText handles a message that is not a command. What Claude returns only
// chooses which of the things anyone may ask for happens next.
func (s *Service) freeText(ctx context.Context, in incoming, a asked) {
	if !s.recall.allow(in.chatID, s.cfg.RateLimitPerHour) {
		s.reply(ctx, in.chatID, i18n.T(in.lang, "rate_limited"))
		return
	}
	earlier := s.recall.swap(in.chatID, in.args)

	if s.intents == nil {
		s.reply(ctx, in.chatID, i18n.T(in.lang, "llm_unavailable"))
		return
	}
	used, err := s.requests.Store().Count(ctx, llmCounter)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if used > s.cfg.LLMDailyLimit {
		s.log.Warn("daily language model limit reached", "limit", s.cfg.LLMDailyLimit)
		s.reply(ctx, in.chatID, i18n.T(in.lang, "llm_unavailable"))
		return
	}

	s.typing(ctx, in.chatID)
	got, err := s.intents.Parse(ctx, earlier, in.args)
	if err != nil {
		key := "llm_unavailable"
		if errors.Is(err, intent.ErrNotUnderstood) {
			key = "not_understood"
		}
		s.log.Warn("message not read", "chat_id", in.chatID, "error", err)
		s.reply(ctx, in.chatID, i18n.T(in.lang, key))
		return
	}
	s.act(ctx, in, a, got)
}

func (s *Service) act(ctx context.Context, in incoming, a asked, got intent.Result) {
	switch got.Intent {
	case intent.Request:
		if got.Kind == intent.Music {
			s.reply(ctx, in.chatID, i18n.T(in.lang, "music_unsupported"))
			return
		}
		if got.Title == "" {
			s.reply(ctx, in.chatID, i18n.T(in.lang, "not_understood"))
			return
		}
		q := request.Query{Title: got.Title, Alternative: got.Original, Year: got.Year}
		switch got.Kind {
		case intent.Movie:
			q.Kind = arr.Movie
		case intent.Series:
			q.Kind = arr.Series
		}
		if got.Scope == intent.SeasonsSpecific && got.Season > 0 {
			q.Season = got.Season
		}
		s.search(ctx, a, q)
	case intent.Status:
		s.status(ctx, a)
	case intent.Upcoming:
		s.upcoming(ctx, a)
	case intent.Cancel:
		s.cancelList(ctx, a)
	default:
		s.sendHelp(ctx, in)
	}
}
