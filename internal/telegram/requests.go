package telegram

import (
	"context"
	"errors"
	"html"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

// The buttons on a requester's card, and /cancel.
const (
	actionSubmit = "submit"
	actionNext   = "next"
	actionCancel = "cancel"
)

// offer is what the card of a title can lead to.
func offer(st request.Status) (operation, label string) {
	switch st.State {
	case request.Missing:
		return request.OpAdd, "button_request"
	case request.Tracked:
		return request.OpSearch, "button_search_again"
	}
	return "", ""
}

// offerCard sends a card with the buttons that turn it into a request. The
// approver's own card is the approval card.
func (s *Service) offerCard(ctx context.Context, a asked, m request.Media, st request.Status, operation, label string) {
	draft, err := s.requests.Draft(ctx, m, operation, request.Requester{
		ChatID: a.chatID, UserID: a.userID, Name: a.name, ChatTitle: a.chatTitle, Text: a.text, Lang: a.lang,
	})
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if s.requests.Merged(draft) {
		s.submit(ctx, a, draft.ID)
		return
	}

	first := []models.InlineKeyboardButton{}
	for _, b := range []struct{ text, action string }{
		{label, actionSubmit}, {"button_not_this", actionNext}, {"button_cancel", actionCancel},
	} {
		button, err := s.button(ctx, i18n.T(a.lang, b.text), a.userID, b.action, draft.ID, nil, pickTTL)
		if err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
		first = append(first, button)
	}
	keyboard := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{first[:1], first[1:]}}
	if _, err := s.sendCard(ctx, a.chatID, a.lang, m, s.statusBlocks(a.lang, st), keyboard); err != nil {
		s.log.Warn("send failed", "chat_id", a.chatID, "error", err)
	}
}

func (s *Service) submit(ctx context.Context, a asked, id int64) {
	res, err := s.requests.Submit(ctx, id)
	switch {
	case errors.Is(err, store.ErrState):
		s.reply(ctx, a.chatID, i18n.T(a.lang, "already_handled"))
	case err != nil:
		s.replyFailure(ctx, a, err)
	case res.Watching:
		s.reply(ctx, a.chatID, i18n.T(a.lang, "already_requested", "title", html.EscapeString(i18n.Isolate(res.Request.Title))))
	case !s.requests.Merged(res.Request):
		s.reply(ctx, a.chatID, i18n.T(a.lang, "sent_for_approval"))
	}
	s.kick()
}

// removeButtons takes the buttons off a card that has been used.
func (s *Service) removeButtons(ctx context.Context, chatID int64, messageID int) {
	if messageID == 0 {
		return
	}
	_, err := s.api.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{ChatID: chatID, MessageID: messageID})
	if err != nil && !notModified(err) {
		s.log.Debug("removing buttons failed", "chat_id", chatID, "error", err)
	}
}

// next drops the card and shows the following result.
func (s *Service) next(ctx context.Context, a asked, r store.Request) {
	m, err := request.MediaOf(r)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if len(m.Alternatives) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "no_more"))
		return
	}
	following := m.Alternatives[0]
	following.Alternatives = m.Alternatives[1:]
	a.text = r.OriginalText
	s.show(ctx, a, following)
}

// cancelList shows the chat's own requests that can still be withdrawn.
func (s *Service) cancelList(ctx context.Context, a asked) {
	list, err := s.requests.Store().ForChat(ctx, a.chatID, request.AwaitingApproval)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	var rows [][]models.InlineKeyboardButton
	for _, r := range list {
		if r.RequesterUser != a.userID || r.RequesterChat != a.chatID {
			continue
		}
		button, err := s.button(ctx, "✖ "+i18n.Isolate(cut(r.Title, 50)), a.userID, actionCancel, r.ID, nil, pickTTL)
		if err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
		rows = append(rows, []models.InlineKeyboardButton{button})
	}
	if len(rows) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "nothing_to_cancel"))
		return
	}
	if _, err := s.api.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: a.chatID, Text: i18n.T(a.lang, "choose_cancel"),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	}); err != nil {
		s.log.Warn("send failed", "chat_id", a.chatID, "error", err)
	}
}

// onRequester handles a requester's button. The caller has checked that the
// presser is the person the button was made for.
func (s *Service) onRequester(ctx context.Context, a asked, action store.Action, messageID int) {
	r, err := s.requests.Store().Request(ctx, action.RequestID)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	s.removeButtons(ctx, a.chatID, messageID)
	switch action.Action {
	case actionSubmit:
		s.submit(ctx, a, r.ID)
	case actionNext:
		if _, err := s.requests.Cancel(ctx, r.ID, a.userID); err != nil {
			s.reply(ctx, a.chatID, i18n.T(a.lang, "already_handled"))
			return
		}
		s.next(ctx, a, r)
	case actionCancel:
		if _, err := s.requests.Cancel(ctx, r.ID, a.userID); err != nil {
			s.reply(ctx, a.chatID, i18n.T(a.lang, "already_handled"))
			return
		}
		s.reply(ctx, a.chatID, i18n.T(a.lang, "cancelled"))
		s.kick()
	}
}
