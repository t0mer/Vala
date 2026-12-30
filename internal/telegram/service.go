// Package telegram talks to Telegram: it checks access, routes commands and
// sends messages.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/health"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/tracker"
)

// ErrConflict means another process polls the same bot token.
var ErrConflict = errors.New("telegram reports a conflict: another copy is polling this bot token, or a webhook is set")

const (
	pollTimeout = time.Minute
	// shutdownGrace leaves room to exit within the 10 seconds allowed.
	shutdownGrace = 8 * time.Second
)

// Options configure a Service.
type Options struct {
	// Intents reads free text. Without it only the commands work.
	Intents  Understander
	Config   *config.Config
	Log      *slog.Logger
	Requests *request.Service
	// ServerURL replaces the Telegram API address in tests.
	ServerURL string
}

// Service is the running bot.
type Service struct {
	cfg       *config.Config
	log       *slog.Logger
	serverURL string
	requests  *request.Service
	wake      chan struct{}
	edits     *editLimit
	recall    *recall
	intents   Understander
	// checked is closed once the setup has been checked at startup.
	checked chan struct{}

	api      *bot.Bot
	username string
	botID    int64

	strangers *dailyLimit
}

// New returns a Service that is not yet connected.
func New(o Options) *Service {
	return &Service{
		cfg:       o.Config,
		log:       o.Log,
		serverURL: o.ServerURL,
		requests:  o.Requests,
		wake:      make(chan struct{}, 1),
		edits:     newEditLimit(time.Now),
		recall:    newRecall(time.Now),
		intents:   o.Intents,
		checked:   make(chan struct{}),
		strangers: newDailyLimit(strangerRepliesPerDay, time.Now),
	}
}

// pollClient watches the long poll: a success is the bot's heartbeat, and a
// conflict is fatal.
type pollClient struct {
	http       *http.Client
	onPoll     func()
	onConflict func()
}

func (p *pollClient) Do(req *http.Request) (*http.Response, error) {
	// The request comes from the Telegram library, aimed at the fixed API host.
	resp, err := p.http.Do(req) // #nosec G704
	if err == nil && strings.HasSuffix(req.URL.Path, "/getUpdates") {
		switch resp.StatusCode {
		case http.StatusOK:
			p.onPoll()
		case http.StatusConflict:
			p.onConflict()
		}
	}
	return resp, err
}

// Run connects and polls until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	client := &pollClient{
		http: &http.Client{Timeout: pollTimeout},
		onPoll: func() {
			if err := health.Beat(s.cfg.DataDir); err != nil {
				s.log.Error("heartbeat failed", "error", err)
			}
		},
		onConflict: func() { cancel(ErrConflict) },
	}
	opts := []bot.Option{
		bot.WithHTTPClient(pollTimeout, client),
		bot.WithSkipGetMe(),
		bot.WithDefaultHandler(s.handle),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message", "callback_query"}),
		bot.WithShutdownGrace(shutdownGrace),
		bot.WithErrorsHandler(func(err error) { s.log.Warn("telegram error", "error", err) }),
	}
	if s.serverURL != "" {
		opts = append(opts, bot.WithServerURL(s.serverURL))
	}

	api, err := bot.New(s.cfg.TelegramToken.Reveal(), opts...)
	if err != nil {
		return fmt.Errorf("creating telegram client: %w", err)
	}
	s.api = api

	me, err := api.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("connecting to telegram: %w", err)
	}
	s.username, s.botID = me.Username, me.ID
	s.log.Info("connected to telegram", "bot", me.Username)

	if _, err := api.GetChat(ctx, &bot.GetChatParams{ChatID: s.cfg.ApproverChatID}); err != nil {
		s.log.Error("the approver has not started the bot, so it cannot message them: the approver must open the bot and press Start; requests wait in /pending",
			"chat_id", s.cfg.ApproverChatID, "error", err)
	}

	var background sync.WaitGroup
	if s.requests != nil {
		background.Go(func() {
			s.reportSetup(ctx)
			close(s.checked)
		})
		background.Go(func() { s.maintain(ctx) })
		background.Go(func() { s.sendOutbox(ctx) })
		background.Go(func() { tracker.New(s.cfg, s.requests, s, s.log).Run(ctx) })
	}
	api.Start(ctx)
	cancel(nil)
	background.Wait()

	if cause := context.Cause(ctx); errors.Is(cause, ErrConflict) {
		return cause
	}
	return nil
}

func (s *Service) handle(ctx context.Context, _ *bot.Bot, u *models.Update) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("handler panic", "update_id", u.ID, "panic", fmt.Sprint(r))
		}
	}()
	switch {
	case u.Message != nil:
		s.onMessage(ctx, u.Message)
	case u.CallbackQuery != nil:
		s.onCallback(ctx, u.CallbackQuery)
	}
}
