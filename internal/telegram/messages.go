package telegram

import (
	"context"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
)

// incoming is a message addressed to Vala.
type incoming struct {
	chatID int64
	userID int64
	// command is the command name without the slash or bot name, or "".
	command string
	// args is the text after the command, or the whole text without the
	// mention of Vala.
	args string
	lang string
}

// parse returns the message, and false when it is not addressed to Vala: in
// groups she reacts only to commands, mentions and replies to her.
func (s *Service) parse(m *models.Message) (incoming, bool) {
	text := strings.TrimSpace(m.Text)
	in := incoming{chatID: m.Chat.ID, lang: i18n.Detect(text, s.cfg.DefaultLanguage)}
	if m.From != nil {
		in.userID = m.From.ID
	}
	if text == "" {
		return in, false
	}
	group := m.Chat.Type != models.ChatTypePrivate

	if strings.HasPrefix(text, "/") {
		head, rest, _ := strings.Cut(text, " ")
		if i := strings.IndexByte(head, '\n'); i >= 0 {
			head, rest = head[:i], head[i+1:]+" "+rest
		}
		name, target, addressed := strings.Cut(head[1:], "@")
		if addressed && !strings.EqualFold(target, s.username) {
			return in, false
		}
		in.command = strings.ToLower(name)
		in.args = strings.TrimSpace(rest)
		return in, true
	}

	mention := "@" + strings.ToLower(s.username)
	mentioned := false
	var kept []string
	for _, word := range strings.Fields(text) {
		if strings.ToLower(strings.TrimRight(word, ",.:!?")) == mention {
			mentioned = true
			continue
		}
		kept = append(kept, word)
	}
	replied := m.ReplyToMessage != nil && m.ReplyToMessage.From != nil && m.ReplyToMessage.From.ID == s.botID
	if group && !mentioned && !replied {
		return in, false
	}
	in.args = strings.Join(kept, " ")
	return in, true
}

func (s *Service) onMessage(ctx context.Context, m *models.Message) {
	// Access comes first: nothing else looks at a stranger's message.
	allowed := s.cfg.Allowed(m.Chat.ID)
	in, ok := s.parse(m)
	if !ok {
		return
	}
	if !allowed {
		s.onStranger(ctx, in)
		return
	}

	s.log.Info("message", "chat_id", in.chatID, "command", in.command)
	s.log.Debug("message text", "chat_id", in.chatID, "text", m.Text)

	a := asked{chatID: in.chatID, userID: in.userID, lang: in.lang, name: displayName(m.From), chatTitle: m.Chat.Title, text: m.Text}
	if s.declineReason(ctx, m, in) {
		return
	}

	switch in.command {
	case "status":
		s.status(ctx, a)
	case "upcoming":
		s.upcoming(ctx, a)
	case "health":
		if in.userID != s.cfg.ApproverChatID || in.chatID != s.cfg.ApproverChatID {
			s.sendHelp(ctx, in)
			return
		}
		s.health(ctx, a)
	case "cancel":
		s.cancelList(ctx, a)
	case "pending":
		if in.userID != s.cfg.ApproverChatID || in.chatID != s.cfg.ApproverChatID {
			s.sendHelp(ctx, in)
			return
		}
		s.pending(ctx, a)
	case "id":
		s.reply(ctx, in.chatID, i18n.T(in.lang, "your_chat_id", "id", in.chatID))
	case "movie", "show":
		kind := arr.Movie
		if in.command == "show" {
			kind = arr.Series
		}
		switch {
		case !s.enabled(kind):
			s.reply(ctx, in.chatID, i18n.T(in.lang, "disabled_"+kind))
		case in.args == "":
			s.askTitle(ctx, m, in.lang, kind)
		default:
			s.searchTitle(ctx, a, kind, in.args)
		}
	case "":
		if in.args == "" {
			s.sendHelp(ctx, in)
			return
		}
		a.text = in.args
		if kind := s.asking(m); kind != "" {
			s.searchTitle(ctx, a, kind, in.args)
			return
		}
		s.freeText(ctx, in, a)
	default:
		s.sendHelp(ctx, in)
	}
}

// splitYear takes a year off the end of a title: "Dune 2021" or "Dune (2021)".
// A title that is only a number, such as "1984", stays a title.
func splitYear(s string) (string, int) {
	i := strings.LastIndexByte(s, ' ')
	if i < 0 {
		return s, 0
	}
	tail := strings.Trim(s[i+1:], "()")
	year, err := strconv.Atoi(tail)
	if err != nil || len(tail) != 4 || year < 1880 || year > time.Now().Year()+5 {
		return s, 0
	}
	return strings.TrimSpace(s[:i]), year
}

// onStranger tells a chat that is not allowed its id, and nothing else.
func (s *Service) onStranger(ctx context.Context, in incoming) {
	if in.command != "start" && in.command != "id" {
		return
	}
	if !s.strangers.allow(in.chatID) {
		return
	}
	s.log.Info("access request", "chat_id", in.chatID)
	s.reply(ctx, in.chatID, i18n.T(in.lang, "no_access", "id", in.chatID))
}

func (s *Service) sendHelp(ctx context.Context, in incoming) {
	text := i18n.T(in.lang, "help", "name", html.EscapeString(i18n.Isolate(s.cfg.BotName)))
	if in.chatID == s.cfg.ApproverChatID {
		text += "\n\n" + i18n.T(in.lang, "help_approver")
	}
	s.reply(ctx, in.chatID, text)
}

// send sends an HTML message. Outside strings must already be escaped.
func (s *Service) send(ctx context.Context, chatID int64, text string) (int, error) {
	msg, err := s.api.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:    chatID,
		Text:      text,
		ParseMode: models.ParseModeHTML,
	})
	if err != nil {
		return 0, err
	}
	return msg.ID, nil
}

// reply is send for answers that are not retried.
func (s *Service) reply(ctx context.Context, chatID int64, text string) {
	if _, err := s.send(ctx, chatID, text); err != nil {
		s.log.Warn("send failed", "chat_id", chatID, "error", err)
	}
}
