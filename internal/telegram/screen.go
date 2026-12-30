package telegram

import (
	"context"
	"errors"
	"html"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/internal/tracker"
)

const (
	// Telegram allows about one edit a second in a private chat and twenty
	// messages a minute in a group; Vala keeps to less.
	privateEditGap    = time.Second
	groupEditsPerMin  = 10
	screenCallTimeout = 5 * time.Second
)

// editLimit paces progress edits. A skipped update is dropped, never queued.
type editLimit struct {
	mu      sync.Mutex
	now     func() time.Time
	blocked time.Time
	chats   map[int64][]time.Time
	edited  map[int64]time.Time
}

func newEditLimit(now func() time.Time) *editLimit {
	return &editLimit{now: now, chats: map[int64][]time.Time{}, edited: map[int64]time.Time{}}
}

func (l *editLimit) allow(chatID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Before(l.blocked) {
		return false
	}
	recent := slices.DeleteFunc(l.chats[chatID], func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	l.chats[chatID] = recent
	if chatID < 0 && len(recent) >= groupEditsPerMin {
		return false
	}
	if chatID > 0 && len(recent) > 0 && now.Sub(recent[len(recent)-1]) < privateEditGap {
		return false
	}
	l.chats[chatID] = append(recent, now)
	return true
}

func (l *editLimit) block(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.blocked = l.now().Add(d)
}

func (l *editLimit) lastEdit(requestID int64) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.edited[requestID]
}

func (l *editLimit) note(requestID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.edited[requestID] = l.now()
}

func (l *editLimit) forget(requestID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.edited, requestID)
}

func progressText(lang string, r store.Request, v tracker.View) string {
	title := r.Title
	if r.Year > 0 {
		title += " (" + itoa(r.Year) + ")"
	}
	lines := []string{"⬇️ " + html.EscapeString(i18n.Isolate(cut(title, 200))), html.EscapeString(progressLine(lang, v.Progress))}
	if v.Total > 0 {
		lines = append(lines, i18n.T(lang, "episodes_ready", "ready", v.Ready, "total", v.Total))
	}
	return strings.Join(lines, "\n")
}

// Progress keeps one progress message per downloading request up to date, the
// one updated longest ago first.
func (s *Service) Progress(ctx context.Context, updates []tracker.Update) {
	if s.cfg.ProgressInterval <= 0 {
		return
	}
	slices.SortStableFunc(updates, func(a, b tracker.Update) int {
		return s.edits.lastEdit(a.Request.ID).Compare(s.edits.lastEdit(b.Request.ID))
	})
	for _, u := range updates {
		if ctx.Err() != nil {
			return
		}
		r := u.Request
		if r.ProgressOff {
			continue
		}
		text := progressText(r.Lang, r, u.View)
		if r.ProgressMsg != 0 && text == r.ProgressText {
			continue
		}
		if !s.edits.allow(r.RequesterChat) {
			continue
		}
		s.showProgress(ctx, r, text)
	}
}

func (s *Service) showProgress(ctx context.Context, r store.Request, text string) {
	ctx, cancel := context.WithTimeout(ctx, screenCallTimeout)
	defer cancel()

	messageID, off := r.ProgressMsg, false
	var err error
	if messageID == 0 {
		messageID, err = s.send(ctx, r.RequesterChat, text)
	} else {
		_, err = s.api.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID: r.RequesterChat, MessageID: messageID, Text: text, ParseMode: models.ParseModeHTML,
		})
	}
	var tooMany *bot.TooManyRequestsError
	switch {
	case err == nil || notModified(err):
		s.edits.note(r.ID)
	case messageGone(err):
		// The person deleted it: do not send another.
		off = true
	case errors.As(err, &tooMany):
		s.edits.block(time.Duration(max(tooMany.RetryAfter, 1)) * time.Second)
		return
	default:
		s.log.Warn("progress not shown", "chat_id", r.RequesterChat, "error", err)
		return
	}
	s.saveProgress(ctx, r, messageID, text, off)
}

func (s *Service) saveProgress(ctx context.Context, r store.Request, messageID int, text string, off bool) {
	_, err := s.requests.Store().Update(ctx, r.ID, []string{r.State}, func(r *store.Request) (store.Change, error) {
		r.ProgressMsg, r.ProgressText, r.ProgressOff = messageID, text, off
		return store.Change{}, nil
	})
	if err != nil && !errors.Is(err, store.ErrState) {
		s.log.Error("saving the progress message", "request", r.ID, "error", err)
	}
}

// Finished turns the progress message into its last word. The news itself is
// sent as a new message, because an edit notifies nobody.
func (s *Service) Finished(ctx context.Context, r store.Request) {
	s.edits.forget(r.ID)
	if r.ProgressMsg == 0 || r.ProgressOff {
		return
	}
	key := "card_ready"
	if r.State != request.Ready {
		key = "progress_stopped"
	}
	s.showProgress(ctx, r, "<b>"+html.EscapeString(i18n.Isolate(cut(r.Title, 200)))+"</b>\n"+i18n.T(r.Lang, key))
}
