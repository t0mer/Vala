package telegram

import (
	"context"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
)

// askTitle answers /movie or /show sent without a title: Telegram opens a reply
// box under the question, for the person who sent the command only.
func (s *Service) askTitle(ctx context.Context, m *models.Message, lang, kind string) {
	if _, err := s.api.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:          m.Chat.ID,
		Text:            i18n.T(lang, "ask_"+kind),
		ReplyParameters: &models.ReplyParameters{MessageID: m.ID, AllowSendingWithoutReply: true},
		ReplyMarkup: &models.ForceReply{
			ForceReply:            true,
			Selective:             true,
			InputFieldPlaceholder: i18n.T(lang, "ask_"+kind+"_hint"),
		},
	}); err != nil {
		s.log.Warn("send failed", "chat_id", m.Chat.ID, "error", err)
	}
}

// asking returns the kind that m answers, when m replies to a question from
// askTitle. The question itself says what was asked, so nothing is stored and
// an answer still works after a restart.
func (s *Service) asking(m *models.Message) string {
	to := m.ReplyToMessage
	if to == nil || to.From == nil || to.From.ID != s.botID {
		return ""
	}
	for _, kind := range []string{arr.Movie, arr.Series} {
		if to.Text == i18n.T(i18n.He, "ask_"+kind) || to.Text == i18n.T(i18n.En, "ask_"+kind) {
			return kind
		}
	}
	return ""
}

// searchTitle looks up a title typed for /movie or /show, without the language
// model.
func (s *Service) searchTitle(ctx context.Context, a asked, kind, text string) {
	title, year := splitYear(text)
	s.search(ctx, a, request.Query{Title: title, Year: year, Kind: kind})
}
