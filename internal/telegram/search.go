package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"slices"
	"strconv"
	"strings"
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
	// name and chatTitle describe the person to the approver.
	name      string
	chatTitle string
	// text is what the person wrote.
	text string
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
	// With one kind turned off, the list must not offer it.
	if q.Kind == "" {
		switch {
		case !s.enabled(arr.Movie):
			q.Kind = arr.Series
		case !s.enabled(arr.Series):
			q.Kind = arr.Movie
		}
	}
	s.typing(ctx, a.chatID)
	found, err := s.requests.Catalog().Find(ctx, q)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if len(found.All) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "not_found", "title", html.EscapeString(i18n.Isolate(cut(q.Title, 200)))))
		return
	}
	for i := range found.All {
		found.All[i].Wanted = q.Season
	}
	// A card is shown at once only when there is nothing to choose between: one
	// result, or one that matches both the title and the year asked for.
	if len(found.All) == 1 || (found.Exact != nil && q.Year > 0) {
		chosen := found.All[0]
		if found.Exact != nil {
			chosen = *found.Exact
		}
		for _, m := range found.All {
			if len(chosen.Alternatives) < request.MaxChoices-1 && (m.ExternalID() != chosen.ExternalID() || m.Kind != chosen.Kind) {
				chosen.Alternatives = append(chosen.Alternatives, m)
			}
		}
		s.show(ctx, a, chosen)
		return
	}
	s.choose(ctx, a, firstChoices(found))
}

// firstChoices returns the results to list, with an exact title first so that
// the limit cannot leave it out.
func firstChoices(found request.Found) []request.Media {
	options := slices.Clone(found.All)
	if found.Exact != nil {
		i := slices.IndexFunc(options, func(m request.Media) bool {
			return m.Kind == found.Exact.Kind && m.ExternalID() == found.Exact.ExternalID()
		})
		exact := options[i]
		options = slices.Insert(slices.Delete(options, i, i+1), 0, exact)
	}
	return options[:min(len(options), request.MaxChoices)]
}

// pick is what a choice button stands for.
type pick struct {
	Media request.Media `json:"media"`
	Text  string        `json:"text"`
}

// choose offers the results as buttons. Nothing picks for the person.
func (s *Service) choose(ctx context.Context, a asked, options []request.Media) {
	var rows [][]models.InlineKeyboardButton
	for i, m := range options {
		choice := pick{Media: m, Text: a.text}
		choice.Media.Alternatives = append(append([]request.Media{}, options[:i]...), options[i+1:]...)
		label := "🎬 "
		if m.Kind == arr.Series {
			label = "📺 "
		}
		label += i18n.Isolate(cut(m.Title, 50))
		if m.Year > 0 {
			label += " (" + strconv.Itoa(m.Year) + ")"
		}
		button, err := s.button(ctx, label, a.userID, actionPick, 0, choice, pickTTL)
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
	id, err := s.requests.Store().SaveAction(ctx, store.Action{
		Action: action, RequestID: requestID, Value: string(data), UserID: userID, Expires: s.requests.Store().Now().Add(ttl),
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
	status, err := s.requests.Catalog().Check(ctx, &m)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if operation, choices := offer(a.lang, m, status); operation != "" {
		s.offerCard(ctx, a, m, status, operation, choices)
		return
	}
	if _, err := s.sendCard(ctx, a.chatID, a.lang, m, s.statusBlocks(a.lang, status), nil); err != nil {
		s.log.Warn("send failed", "chat_id", a.chatID, "error", err)
	}
	// There is nothing to ask for, but someone else's request may be the
	// reason it is on its way; then this chat hears about it too.
	if status.State == request.Available || status.State == request.ProbablyAvailable {
		return
	}
	watching, err := s.requests.Watch(ctx, m, store.Watcher{ChatID: a.chatID, Lang: a.lang})
	if err != nil {
		s.log.Error("adding a watcher", "chat_id", a.chatID, "error", err)
		return
	}
	if watching {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "already_requested", "title", html.EscapeString(i18n.Isolate(m.Title))))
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
	messageID, title := 0, ""
	if m := q.Message.Message; m != nil {
		chat, messageID, title = m.Chat.ID, m.ID, m.Chat.Title
	} else if m := q.Message.InaccessibleMessage; m != nil {
		chat = m.Chat.ID
	}
	if !s.cfg.Allowed(chat) {
		return
	}
	lang := s.cfg.DefaultLanguage
	if m := q.Message.Message; m != nil {
		lang = i18n.Detect(m.Caption+m.Text, lang)
	}

	action, err := s.requests.Store().Action(ctx, q.Data)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.answer(ctx, q.ID, i18n.T(lang, "button_expired"))
		return
	case err != nil:
		s.log.Error("reading action", "error", err)
		s.answer(ctx, q.ID, i18n.T(lang, "error"))
		return
	// Approval is checked against the person pressing, not only the chat.
	case approverAction(action.Action) && q.From.ID != s.cfg.ApproverChatID:
		s.answer(ctx, q.ID, i18n.T(lang, "not_approver"))
		return
	case action.UserID != q.From.ID:
		s.answer(ctx, q.ID, i18n.T(lang, "not_yours"))
		return
	}
	s.answer(ctx, q.ID, "")
	a := asked{chatID: chat, userID: q.From.ID, lang: lang, name: displayName(&q.From), chatTitle: title}

	switch {
	case action.Action == actionPick:
		var choice pick
		if err := json.Unmarshal([]byte(action.Value), &choice); err != nil {
			s.log.Error("reading action value", "error", err)
			return
		}
		a.text = choice.Text
		s.show(ctx, a, choice.Media)
	case approverAction(action.Action):
		var value string
		if err := json.Unmarshal([]byte(action.Value), &value); err != nil {
			s.log.Error("reading action value", "error", err)
			return
		}
		s.onApprover(ctx, a, action, value)
	default:
		s.onRequester(ctx, a, action, messageID)
	}
}

// displayName is how the approver sees who asked.
func displayName(u *models.User) string {
	if u == nil {
		return ""
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if u.Username != "" {
		name = strings.TrimSpace(name + " @" + u.Username)
	}
	return name
}

func (s *Service) answer(ctx context.Context, id, text string) {
	if _, err := s.api.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: id, Text: text}); err != nil {
		s.log.Debug("answering callback failed", "error", err)
	}
}
