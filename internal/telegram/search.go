package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"strconv"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

const (
	actionPick = "pick"
	pickTTL    = 24 * time.Hour
)

// asked is who is looking, and in what words.
type asked struct {
	chatID int64
	userID int64
	lang   string
}

func (s *Service) typing(ctx context.Context, chatID int64) {
	if _, err := s.api.SendChatAction(ctx, &bot.SendChatActionParams{ChatID: chatID, Action: models.ChatActionTyping}); err != nil {
		s.log.Debug("typing failed", "chat_id", chatID, "error", err)
	}
}

// enabled reports whether there is a label for the kind.
func (s *Service) enabled(kind string) bool {
	if kind == arr.Series {
		return len(s.cfg.LabelsShows) > 0
	}
	return len(s.cfg.LabelsMovies) > 0
}

// search handles /movie, /show and understood free text.
func (s *Service) search(ctx context.Context, a asked, q request.Query) {
	if q.Kind != "" && !s.enabled(q.Kind) {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "disabled_"+q.Kind))
		return
	}
	s.typing(ctx, a.chatID)
	found, err := s.catalog.Find(ctx, q)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if len(found.All) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "not_found", "title", html.EscapeString(i18n.Isolate(cut(q.Title, 200)))))
		return
	}
	if found.Exact != nil {
		s.show(ctx, a, *found.Exact)
		return
	}
	s.choose(ctx, a, found.All[:min(len(found.All), request.MaxChoices)])
}

// choose offers the results as buttons. Nothing picks for the person.
func (s *Service) choose(ctx context.Context, a asked, options []request.Media) {
	var rows [][]models.InlineKeyboardButton
	for _, m := range options {
		label := "🎬 "
		if m.Kind == arr.Series {
			label = "📺 "
		}
		label += i18n.Isolate(cut(m.Title, 50))
		if m.Year > 0 {
			label += " (" + strconv.Itoa(m.Year) + ")"
		}
		button, err := s.button(ctx, label, a.userID, actionPick, 0, m, pickTTL)
		if err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
		rows = append(rows, []models.InlineKeyboardButton{button})
	}
	if _, err := s.api.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:      a.chatID,
		Text:        i18n.T(a.lang, "choose"),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	}); err != nil {
		s.log.Warn("send failed", "chat_id", a.chatID, "error", err)
	}
}

// button stores what a press does and returns a button holding only its id.
func (s *Service) button(ctx context.Context, text string, userID int64, action string, requestID int64, value any, ttl time.Duration) (models.InlineKeyboardButton, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return models.InlineKeyboardButton{}, err
	}
	id, err := s.store.SaveAction(ctx, store.Action{
		Action: action, RequestID: requestID, Value: string(data), UserID: userID, Expires: s.store.Now().Add(ttl),
	})
	if err != nil {
		return models.InlineKeyboardButton{}, err
	}
	return models.InlineKeyboardButton{Text: text, CallbackData: id}, nil
}

// show checks the title and sends its card.
func (s *Service) show(ctx context.Context, a asked, m request.Media) {
	if !s.enabled(m.Kind) {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "disabled_"+m.Kind))
		return
	}
	s.typing(ctx, a.chatID)
	status, err := s.catalog.Check(ctx, &m)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if _, err := s.sendCard(ctx, a.chatID, a.lang, m, s.statusBlocks(a.lang, status), nil); err != nil {
		s.log.Warn("send failed", "chat_id", a.chatID, "error", err)
	}
}

func (s *Service) replyFailure(ctx context.Context, a asked, err error) {
	s.log.Warn("lookup failed", "chat_id", a.chatID, "error", err)
	key := "error"
	switch {
	case errors.Is(err, request.ErrDegraded):
		key = "check_failed"
	case errors.Is(err, arr.ErrUnavailable):
		key = "arr_down"
	}
	s.reply(ctx, a.chatID, i18n.T(a.lang, key))
}

// onCallback handles a button press.
func (s *Service) onCallback(ctx context.Context, q *models.CallbackQuery) {
	chat := q.From.ID
	if q.Message.Message != nil {
		chat = q.Message.Message.Chat.ID
	} else if q.Message.InaccessibleMessage != nil {
		chat = q.Message.InaccessibleMessage.Chat.ID
	}
	if !s.cfg.Allowed(chat) {
		return
	}
	lang := s.cfg.DefaultLanguage
	if m := q.Message.Message; m != nil {
		lang = i18n.Detect(m.Caption+m.Text, lang)
	}

	action, err := s.store.Action(ctx, q.Data)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.answer(ctx, q.ID, i18n.T(lang, "button_expired"))
		return
	case err != nil:
		s.log.Error("reading action", "error", err)
		s.answer(ctx, q.ID, i18n.T(lang, "error"))
		return
	case action.UserID != q.From.ID:
		s.answer(ctx, q.ID, i18n.T(lang, "not_yours"))
		return
	}
	s.answer(ctx, q.ID, "")

	if action.Action == actionPick {
		var m request.Media
		if err := json.Unmarshal([]byte(action.Value), &m); err != nil {
			s.log.Error("reading action value", "error", err)
			return
		}
		s.show(ctx, asked{chatID: chat, userID: q.From.ID, lang: lang}, m)
	}
}

func (s *Service) answer(ctx context.Context, id, text string) {
	if _, err := s.api.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: id, Text: text}); err != nil {
		s.log.Debug("answering callback failed", "error", err)
	}
}
