package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"slices"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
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

// choice is one way of asking for the title on a card.
type choice struct {
	text string
	// scope is the part of a series, or empty.
	scope string
}

// maxSeasonButtons keeps the card within a screen.
const maxSeasonButtons = 8

// offer is what the card of a title can lead to.
func offer(lang string, m request.Media, st request.Status) (operation string, choices []choice) {
	switch {
	case st.State == request.Missing && m.Kind == arr.Series:
		return request.OpAdd, []choice{
			{i18n.T(lang, "button_all_seasons"), request.ScopeAll},
			{i18n.T(lang, "button_latest_season"), request.ScopeLatest},
			{i18n.T(lang, "button_future"), request.ScopeFuture},
		}
	case st.State == request.Missing:
		return request.OpAdd, []choice{{text: i18n.T(lang, "button_request")}}
	case st.State == request.Tracked:
		return request.OpSearch, []choice{{text: i18n.T(lang, "button_search_again")}}
	case st.State == request.Partial:
		missing := request.MissingSeasons(st.Seasons)
		if len(missing) == 0 {
			return "", nil
		}
		season := func(n int) choice {
			return choice{i18n.T(lang, "button_season", "season", n), request.SeasonScope([]int{n})}
		}
		if slices.Contains(missing, m.Wanted) {
			return request.OpSeasons, []choice{season(m.Wanted)}
		}
		for _, n := range missing[max(0, len(missing)-maxSeasonButtons):] {
			choices = append(choices, season(n))
		}
		if len(missing) > 1 {
			choices = append(choices, choice{i18n.T(lang, "button_all_missing"), request.SeasonScope(missing)})
		}
		return request.OpSeasons, choices
	}
	return "", nil
}

// offerCard sends a card with the buttons that turn it into a request. The
// approver's own card is the approval card.
func (s *Service) offerCard(ctx context.Context, a asked, m request.Media, st request.Status, operation string, choices []choice) {
	draft, err := s.requests.Draft(ctx, m, operation, request.Requester{
		ChatID: a.chatID, UserID: a.userID, Name: a.name, ChatTitle: a.chatTitle, Text: a.text, Lang: a.lang,
	})
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	// The approver's own request goes straight to the approval card, unless
	// there is still something to choose.
	merged := s.requests.Merged(draft)
	if merged && len(choices) == 1 {
		if choices[0].scope != "" {
			if err := s.requests.Choose(ctx, draft.ID, choices[0].scope); err != nil {
				s.replyFailure(ctx, a, err)
				return
			}
		}
		s.submit(ctx, a, draft.ID)
		return
	}

	var rows [][]models.InlineKeyboardButton
	for _, c := range choices {
		button, err := s.button(ctx, c.text, a.userID, actionSubmit, draft.ID, c.scope, pickTTL)
		if err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
		rows = append(rows, []models.InlineKeyboardButton{button})
	}
	var last []models.InlineKeyboardButton
	for _, b := range []struct{ text, action string }{{"button_not_this", actionNext}, {"button_cancel", actionCancel}} {
		button, err := s.button(ctx, i18n.T(a.lang, b.text), a.userID, b.action, draft.ID, nil, pickTTL)
		if err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
		last = append(last, button)
	}
	keyboard := &models.InlineKeyboardMarkup{InlineKeyboard: append(rows, last)}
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
		var scope string
		if err := json.Unmarshal([]byte(action.Value), &scope); err != nil {
			s.log.Error("reading action value", "error", err)
			return
		}
		if scope != "" {
			if err := s.requests.Choose(ctx, r.ID, scope); err != nil {
				s.reply(ctx, a.chatID, i18n.T(a.lang, "already_handled"))
				return
			}
		}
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
