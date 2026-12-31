package telegram

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/test/faketg"
)

// answer is a reply to a message the bot sent.
func answer(chat, user int64, text, to string) *models.Update {
	u := message(chat, user, text)
	u.Message.ReplyToMessage = &models.Message{ID: 101, From: &models.User{ID: faketg.BotID, IsBot: true}, Text: to}
	return u
}

func TestBareCommandOpensAReplyBox(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(group, member, "/movie@"+faketg.Username))
	ask := h.wait(t, 1, "sendMessage")[0]
	if ask.Params["text"] != i18n.T(i18n.En, "ask_movie") {
		t.Errorf("text = %q", ask.Params["text"])
	}
	var markup models.ForceReply
	if err := json.Unmarshal([]byte(ask.Params["reply_markup"]), &markup); err != nil {
		t.Fatal(err)
	}
	// Selective limits the box to the person whose command this replies to.
	if !markup.ForceReply || !markup.Selective || markup.InputFieldPlaceholder == "" {
		t.Errorf("markup = %+v", markup)
	}
	var reply models.ReplyParameters
	if err := json.Unmarshal([]byte(ask.Params["reply_parameters"]), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.MessageID != 1 {
		t.Errorf("reply to %d, want the command", reply.MessageID)
	}
}

func TestAnsweringTheReplyBoxSearchesThatKind(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(answer(member, member, "Dune 2021", i18n.T(i18n.He, "ask_movie")))
	if card := h.wait(t, 1, "sendPhoto")[0]; !strings.Contains(card.Params["caption"], "(2021)") {
		t.Errorf("caption = %q", card.Params["caption"])
	}

	// There is no film of this name, so a series card means shows were searched.
	h.tg.Push(answer(group, member, "Severance", i18n.T(i18n.En, "ask_series")))
	cards := h.wait(t, 1, "sendMessage")
	if !strings.Contains(cards[0].Params["text"], "Severance") {
		t.Errorf("got %q", cards[0].Params["text"])
	}
}
