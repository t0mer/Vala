package telegram

import (
	"context"
	"errors"
	"html"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

// The buttons on the approver's card.
const (
	actionLabel      = "label"
	actionApprove    = "approve"
	actionDecline    = "decline"
	actionDeclineNow = "decline_now"
	actionBack       = "back"
	actionRetry      = "retry"
	actionNotThis    = "not_this"
	actionWithdraw   = "withdraw"

	stepDeclining = "declining"
)

func approverAction(action string) bool {
	switch action {
	case actionLabel, actionApprove, actionDecline, actionDeclineNow, actionBack, actionRetry, actionNotThis, actionWithdraw:
		return true
	}
	return false
}

func escaped(lang, key string, args ...any) block {
	text := i18n.T(lang, key, args...)
	return block{html.EscapeString(text), text}
}

// approverView builds what the approver's card says and offers for the state
// the request is in.
func (s *Service) approverView(ctx context.Context, r store.Request) ([]block, models.ReplyMarkup, error) {
	lang := s.approverLang(r)
	var out []block
	if !s.requests.Merged(r) {
		who := i18n.Isolate(cut(r.RequesterName, 60))
		if r.ChatTitle != "" {
			who += " · " + i18n.Isolate(cut(r.ChatTitle, 60))
		}
		out = append(out, escaped(lang, "asked_by", "name", who))
	}
	if r.OriginalText != "" {
		out = append(out, escaped(lang, "they_wrote", "text", i18n.Isolate(cut(r.OriginalText, 150))))
	}
	if r.Operation == request.OpSearch {
		out = append(out, escaped(lang, "wants_search"))
	}
	switch seasons := request.SeasonsOf(r); {
	case len(seasons) > 0:
		list := make([]string, len(seasons))
		for i, n := range seasons {
			list[i] = itoa(n)
		}
		out = append(out, escaped(lang, "wants_seasons", "seasons", strings.Join(list, ", ")))
	case r.Kind == arr.Series && r.Operation == request.OpAdd:
		out = append(out, escaped(lang, "scope_"+r.Scope))
	}
	if r.Label != "" {
		out = append(out, escaped(lang, "label_line", "label", r.Label))
	}

	var rows [][]models.InlineKeyboardButton
	add := func(text, action, value string) error {
		ttl := s.cfg.RequestExpiry
		button, err := s.button(ctx, text, s.cfg.ApproverChatID, action, r.ID, value, ttl)
		rows = append(rows, []models.InlineKeyboardButton{button})
		return err
	}

	switch r.State {
	case request.AwaitingApproval:
		ready := true
		if r.Operation == request.OpAdd {
			target, err := s.requests.Target(ctx, r.Kind, r.Label)
			if err != nil {
				return nil, nil, err
			}
			// A single label needs no choosing.
			if r.Label == "" && len(target.Labels) == 1 {
				if r, err = s.requests.SetLabel(ctx, r.ID, target.Labels[0]); err != nil {
					return nil, nil, err
				}
				return s.approverView(ctx, r)
			}
			// Until a label is chosen there may be no instance to name.
			where := r.Where()
			if target.Instance != "" {
				where = target.Instance
			}
			out = append(out, escaped(lang, "service_line", "service", where))
			if target.Profile != "" {
				out = append(out, escaped(lang, "profile_line", "profile", i18n.Isolate(target.Profile)))
			}
			if target.Root != "" {
				out = append(out, escaped(lang, "root_line", "path", i18n.Isolate(target.Root)))
			}
			if target.FreeBytes != nil {
				free := *target.FreeBytes >> 30
				out = append(out, escaped(lang, "free_line", "free", free))
				if free < int64(s.cfg.MinFreeGB) {
					out = append(out, escaped(lang, "low_space", "min", s.cfg.MinFreeGB))
				}
			}
			for _, p := range target.Problems {
				out = append(out, plain("⚠️ "+p))
			}
			if len(target.Labels) == 0 {
				out = append(out, escaped(lang, "no_labels"))
			}
			ready = r.Label != "" && len(target.Problems) == 0 && len(target.Labels) > 0
			if r.Step != stepDeclining {
				for _, label := range target.Labels {
					text := label
					if label == r.Label {
						text = "✓ " + label
					}
					if err := add(text, actionLabel, label); err != nil {
						return nil, nil, err
					}
				}
			}
		}
		if r.Step == stepDeclining {
			out = append(out, escaped(lang, "reason_hint"))
			if err := errors.Join(add(i18n.T(lang, "button_decline_now"), actionDeclineNow, ""), add(i18n.T(lang, "button_back"), actionBack, "")); err != nil {
				return nil, nil, err
			}
			break
		}
		if ready {
			if err := add(i18n.T(lang, "button_approve"), actionApprove, ""); err != nil {
				return nil, nil, err
			}
		}
		var err error
		if s.requests.Merged(r) {
			err = errors.Join(add(i18n.T(lang, "button_not_this"), actionNotThis, ""), add(i18n.T(lang, "button_cancel"), actionWithdraw, ""))
		} else {
			err = add(i18n.T(lang, "button_decline"), actionDecline, "")
		}
		if err != nil {
			return nil, nil, err
		}
	case request.Adding:
		out = append(out, escaped(lang, "card_adding"))
	case request.Failed:
		out = append(out, escaped(lang, "card_failed", "error", cut(r.LastError, 200)))
		if err := errors.Join(add(i18n.T(lang, "button_retry"), actionRetry, ""), add(i18n.T(lang, "button_decline"), actionDeclineNow, "")); err != nil {
			return nil, nil, err
		}
	case request.Declined:
		out = append(out, escaped(lang, "card_declined"))
		if r.DeclineReason != "" {
			out = append(out, plain(cut(r.DeclineReason, 200)))
		}
	case request.Expired:
		out = append(out, escaped(lang, "card_expired"))
	case request.Cancelled:
		out = append(out, escaped(lang, "card_cancelled"))
	case request.Ready:
		out = append(out, escaped(lang, "card_ready"))
	default:
		out = append(out, escaped(lang, "card_approved"))
	}

	var keyboard models.ReplyMarkup
	if len(rows) > 0 {
		keyboard = &models.InlineKeyboardMarkup{InlineKeyboard: rows}
	}
	return out, keyboard, nil
}

// approverLang is the language of the approver's card: the requester's own when
// they are one person, and the default otherwise.
func (s *Service) approverLang(r store.Request) string {
	if s.requests.Merged(r) {
		return r.Lang
	}
	return s.cfg.DefaultLanguage
}

// sendApproval sends a new approver card and remembers where it is.
func (s *Service) sendApproval(ctx context.Context, id int64) error {
	r, err := s.requests.Store().Request(ctx, id)
	if err != nil {
		return ignoreGone(err)
	}
	if r.State != request.AwaitingApproval && r.State != request.Failed {
		return nil
	}
	m, err := request.MediaOf(r)
	if err != nil {
		return err
	}
	state, keyboard, err := s.approverView(ctx, r)
	if err != nil {
		return err
	}
	messageID, photo, err := s.sendCardAs(ctx, s.cfg.ApproverChatID, s.approverLang(r), m, state, keyboard)
	if err != nil {
		return err
	}
	_, err = s.requests.Store().Update(ctx, id, []string{request.AwaitingApproval, request.Failed, r.State}, func(r *store.Request) (store.Change, error) {
		r.ApproverMsg, r.ApproverPhoto = messageID, photo
		return store.Change{}, nil
	})
	return ignoreGone(err)
}

// redraw edits the approver's card to show the request as it now is.
func (s *Service) redraw(ctx context.Context, id int64) error {
	r, err := s.requests.Store().Request(ctx, id)
	if err != nil {
		return ignoreGone(err)
	}
	if r.ApproverMsg == 0 {
		return nil
	}
	m, err := request.MediaOf(r)
	if err != nil {
		return err
	}
	state, keyboard, err := s.approverView(ctx, r)
	if err != nil {
		return err
	}
	lang := s.approverLang(r)
	if r.ApproverPhoto {
		_, err = s.api.EditMessageCaption(ctx, &bot.EditMessageCaptionParams{
			ChatID: s.cfg.ApproverChatID, MessageID: r.ApproverMsg, ParseMode: models.ParseModeHTML,
			Caption: renderCard(lang, m, state, captionLimit), ReplyMarkup: keyboard,
		})
	} else {
		_, err = s.api.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID: s.cfg.ApproverChatID, MessageID: r.ApproverMsg, ParseMode: models.ParseModeHTML,
			Text: renderCard(lang, m, state, textLimit), ReplyMarkup: keyboard,
		})
	}
	if notModified(err) || messageGone(err) {
		return nil
	}
	return err
}

func ignoreGone(err error) error {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrState) {
		return nil
	}
	return err
}

func notModified(err error) bool {
	return err != nil && strings.Contains(err.Error(), "message is not modified")
}

func messageGone(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "message to edit not found") || strings.Contains(text, "MESSAGE_ID_INVALID")
}

// pending sends the approver a fresh card for everything that waits for them.
func (s *Service) pending(ctx context.Context, a asked) {
	list, err := s.requests.Store().InStates(ctx, request.AwaitingApproval, request.Failed)
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if len(list) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "nothing_pending"))
		return
	}
	for _, r := range list {
		if err := s.sendApproval(ctx, r.ID); err != nil {
			s.replyFailure(ctx, a, err)
			return
		}
	}
}

// onApprover handles a button on the approver's card. The caller has checked
// that the presser is the approver.
func (s *Service) onApprover(ctx context.Context, a asked, action store.Action, value string) {
	id := action.RequestID
	var err error
	switch action.Action {
	case actionLabel:
		var r store.Request
		if r, err = s.requests.Store().Request(ctx, id); err == nil {
			var target request.Target
			if target, err = s.requests.Target(ctx, r.Kind, value); err == nil {
				for _, label := range target.Labels {
					if label == value {
						_, err = s.requests.SetLabel(ctx, id, value)
					}
				}
			}
		}
	case actionDecline:
		_, err = s.requests.SetStep(ctx, id, stepDeclining)
	case actionBack:
		_, err = s.requests.SetStep(ctx, id, "")
	case actionDeclineNow:
		_, err = s.requests.Decline(ctx, id, a.userID, "")
	case actionApprove:
		s.typing(ctx, a.chatID)
		_, err = s.requests.Approve(ctx, id, a.userID)
	case actionRetry:
		s.typing(ctx, a.chatID)
		_, err = s.requests.Retry(ctx, id, a.userID)
	case actionWithdraw, actionNotThis:
		var r store.Request
		if r, err = s.requests.Cancel(ctx, id, a.userID); err == nil {
			if action.Action == actionNotThis {
				s.next(ctx, a, r)
			} else {
				s.reply(ctx, a.chatID, i18n.T(a.lang, "cancelled"))
			}
		}
	}

	switch {
	case errors.Is(err, store.ErrState):
		s.reply(ctx, a.chatID, i18n.T(a.lang, "already_handled"))
	case errors.Is(err, request.ErrNoLabel):
		s.reply(ctx, a.chatID, i18n.T(a.lang, "choose_label"))
	case err != nil:
		// A failed add is shown on the card and announced by the outbox.
		if r, readErr := s.requests.Store().Request(ctx, id); readErr != nil || r.State != request.Failed {
			s.replyFailure(ctx, a, err)
		}
	}
	// Label and dialogue buttons change the card at once; the others also
	// queue the redraw, which then finds nothing to change.
	if err := s.redraw(ctx, id); err != nil {
		s.log.Warn("updating the approver card failed", "request", id, "error", err)
	}
	s.kick()
}

// declineReason takes a reply to the approver's card as the reason for a
// refusal, after the approver pressed Decline.
func (s *Service) declineReason(ctx context.Context, m *models.Message, in incoming) bool {
	if in.userID != s.cfg.ApproverChatID || in.chatID != s.cfg.ApproverChatID || in.command != "" || m.ReplyToMessage == nil {
		return false
	}
	r, err := s.requests.Store().ByApproverMessage(ctx, m.ReplyToMessage.ID)
	if err != nil || r.State != request.AwaitingApproval || r.Step != stepDeclining {
		return false
	}
	if _, err := s.requests.Decline(ctx, r.ID, in.userID, cut(strings.TrimSpace(m.Text), 300)); err != nil {
		s.replyFailure(ctx, asked{chatID: in.chatID, userID: in.userID, lang: in.lang}, err)
		return true
	}
	if err := s.redraw(ctx, r.ID); err != nil {
		s.log.Warn("updating the approver card failed", "request", r.ID, "error", err)
	}
	s.kick()
	return true
}
