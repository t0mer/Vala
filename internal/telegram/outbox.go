package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"time"

	"github.com/go-telegram/bot"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

const (
	outboxEvery    = 2 * time.Second
	outboxBatch    = 20
	maxAttempts    = 30
	maxRetryDelay  = time.Hour
	maintainEvery  = time.Minute
	retryBaseDelay = 2 * time.Second
)

// kick wakes the sender without waiting for its next turn.
func (s *Service) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// sendOutbox delivers queued notices until ctx ends. Delivery is at least once.
func (s *Service) sendOutbox(ctx context.Context) {
	ticker := time.NewTicker(outboxEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		if err := s.flush(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("reading the outbox", "error", err)
		}
	}
}

func (s *Service) flush(ctx context.Context) error {
	db := s.requests.Store()
	due, err := db.Due(ctx, outboxBatch)
	if err != nil {
		return err
	}
	for _, n := range due {
		if ctx.Err() != nil {
			return nil
		}
		// A message being sent at shutdown is allowed to finish.
		send, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := s.deliver(send, n)
		if err == nil {
			err = db.Sent(send, n.Key)
			cancel()
			if err != nil {
				return err
			}
			continue
		}
		delay := min(retryBaseDelay<<min(n.Attempts, 20), maxRetryDelay)
		var tooMany *bot.TooManyRequestsError
		if errors.As(err, &tooMany) && tooMany.RetryAfter > 0 {
			delay = time.Duration(tooMany.RetryAfter) * time.Second
		}
		s.log.Warn("notification not sent", "chat_id", n.ChatID, "attempt", n.Attempts+1, "error", err)
		if n.Attempts+1 >= maxAttempts {
			err = db.Sent(send, n.Key)
		} else {
			err = db.Retry(send, n.Key, delay)
		}
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deliver(ctx context.Context, n store.Notice) error {
	var notice request.Notice
	if err := json.Unmarshal([]byte(n.Payload), &notice); err != nil {
		s.log.Error("unreadable notice dropped", "key", n.Key, "error", err)
		return nil
	}
	switch notice.Type {
	case request.NoticeApproval:
		return s.sendApproval(ctx, notice.RequestID)
	case request.NoticeCard:
		return s.redraw(ctx, notice.RequestID)
	}

	lang := notice.Lang
	if lang == "" {
		lang = s.cfg.DefaultLanguage
	}
	var args []any
	for name, value := range notice.Args {
		if name == "title" {
			value = i18n.Isolate(value)
		}
		args = append(args, name, html.EscapeString(value))
	}
	text := i18n.T(lang, notice.Key, args...)
	if notice.Card {
		r, err := s.requests.Store().Request(ctx, notice.RequestID)
		if err != nil {
			return ignoreGone(err)
		}
		m, err := request.MediaOf(r)
		if err != nil {
			return err
		}
		m.Overview = ""
		state := []block{{html: text, plain: html.UnescapeString(text)}}
		if detail := notice.Args["detail"]; detail != "" {
			state = append(state, plain(detail))
		}
		_, err = s.sendCard(ctx, n.ChatID, lang, m, state, nil)
		return err
	}
	_, err := s.send(ctx, n.ChatID, text)
	return err
}

// maintain recovers interrupted adds, expires what nobody answered and cleans
// up, at start and then every minute.
func (s *Service) maintain(ctx context.Context) {
	ticker := time.NewTicker(maintainEvery)
	defer ticker.Stop()
	for {
		if err := s.requests.Recover(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("recovering interrupted requests", "error", err)
		}
		if err := s.requests.Expire(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("expiring old requests", "error", err)
		}
		s.kick()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reportSetup tells the approver what is wrong with the labels and folders. It
// stops nothing.
func (s *Service) reportSetup(ctx context.Context) {
	problems, err := s.requests.Verify(ctx)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("checking labels against arr-mcp", "error", err)
	}
	for _, p := range problems {
		s.log.Warn("setup problem", "problem", p)
		day := s.requests.Store().Now().UTC().Format(time.DateOnly)
		data, err := json.Marshal(request.Notice{Type: request.NoticeText, Key: "setup_problem", Args: map[string]string{"problem": p}})
		if err != nil {
			continue
		}
		if err := s.requests.Store().Enqueue(ctx, store.Notice{Key: "setup:" + day + ":" + p, ChatID: s.cfg.ApproverChatID, Payload: string(data)}); err != nil {
			s.log.Error("queueing a setup problem", "error", err)
		}
	}
	s.kick()
}
