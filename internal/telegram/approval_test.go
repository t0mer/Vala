package telegram

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/test/faketg"
)

// to returns the newest call to chat among the methods, once there are at
// least n of them.
func (h *harness) to(t *testing.T, chat string, n int, methods ...string) faketg.Call {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		var out []faketg.Call
		for _, c := range h.tg.Calls(methods...) {
			if c.Params["chat_id"] == chat {
				out = append(out, c)
			}
		}
		if len(out) >= n {
			return out[len(out)-1]
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited for %d %v to %s; calls: %+v", n, methods, chat, h.tg.Calls())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func find(t *testing.T, c faketg.Call, text string) string {
	t.Helper()
	for _, b := range buttons(t, c) {
		if strings.Contains(b.Text, text) {
			return b.Data
		}
	}
	t.Fatalf("no button %q in %+v", text, buttons(t, c))
	return ""
}

func (h *harness) state(t *testing.T, id int64) string {
	t.Helper()
	r, err := h.requests.Store().Request(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}

func (h *harness) waitState(t *testing.T, id int64, want string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for h.state(t, id) != want {
		if time.Now().After(deadline) {
			t.Fatalf("request %d is %s, want %s", id, h.state(t, id), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ask searches for Dune (2021) as chat and confirms the card. It returns the
// approver's card.
func (h *harness) ask(t *testing.T, chat, user int64, cards int) faketg.Call {
	t.Helper()
	h.tg.Push(message(chat, user, "/movie Dune 2021"))
	id := strconv.FormatInt(chat, 10)
	card := h.to(t, id, 1, "sendPhoto")
	h.press(chat, user, find(t, card, "Request this"), card.MessageID)
	return h.to(t, "500", cards, "sendPhoto")
}

func TestRequestApproveAndAdd(t *testing.T) {
	h := newHarness(t)
	card := h.ask(t, member, member, 1)

	if got := h.to(t, "600", 1, "sendMessage").Params["text"]; got != "Sent for approval." {
		t.Errorf("%q", got)
	}
	for _, want := range []string{"Asked by", "/movie Dune 2021", "Service: radarr", "HD-1080p", "/movies", "Free space: 500 GB"} {
		if !strings.Contains(card.Params["caption"], want) {
			t.Errorf("approver card lacks %q:\n%s", want, card.Params["caption"])
		}
	}
	// Two labels: no approval before one is chosen.
	for _, b := range buttons(t, card) {
		if strings.Contains(b.Text, "Approve") {
			t.Fatal("Approve must wait for a label")
		}
	}
	if n := len(h.arr.Applied("add_media")); n != 0 {
		t.Fatal("nothing may be added before approval")
	}

	h.press(approver, approver, find(t, card, "kids-movies"), card.MessageID)
	edit := h.to(t, "500", 1, "editMessageCaption")
	find(t, edit, "✓ kids-movies")
	approve := find(t, edit, "Approve")

	// A double tap acts once.
	h.press(approver, approver, approve, card.MessageID)
	h.press(approver, approver, approve, card.MessageID)
	h.waitState(t, 1, request.Searching)

	if got := h.to(t, "600", 2, "sendMessage").Params["text"]; !strings.Contains(got, "was approved") {
		t.Errorf("%q", got)
	}
	applied := h.arr.Applied("add_media")
	if len(applied) != 1 {
		t.Fatalf("added %d times", len(applied))
	}
	args := applied[0].Args
	if tags, _ := args["tags"].([]any); len(tags) != 1 || tags[0] != "kids-movies" {
		t.Errorf("tags: %v", args["tags"])
	}
	if args["external_id"] != "438631" || args["quality_profile"] != "HD-1080p" || args["root_folder"] != "/movies" {
		t.Errorf("%v", args)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		edits := h.tg.Calls("editMessageCaption")
		last := edits[len(edits)-1]
		if strings.Contains(last.Params["caption"], "Approved and added") && last.Params["reply_markup"] == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the card was not closed: %+v", last.Params)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOnlyTheApproverDecides(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"movies"}
	card := h.ask(t, group, member, 1)
	approve := find(t, card, "Approve")

	// Someone else, even in a chat the card was forwarded to, cannot approve.
	h.press(group, member, approve, card.MessageID)
	answers := h.wait(t, 2, "answerCallbackQuery")
	if !strings.Contains(answers[1].Params["text"], "Only the approver") {
		t.Errorf("%+v", answers[1].Params)
	}
	h.press(approver, member, approve, card.MessageID)
	h.wait(t, 3, "answerCallbackQuery")
	if s := h.state(t, 1); s != request.AwaitingApproval || len(h.arr.Calls("add_media")) != 0 {
		t.Fatalf("state %s", s)
	}
	if _, err := h.requests.Approve(context.Background(), 1, member); err == nil {
		t.Fatal("the service itself refuses others")
	}
}

func TestSecondPersonBecomesAWatcher(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"movies"}
	card := h.ask(t, member, member, 1)

	h.tg.Push(message(group, approver+1, "/movie Dune 2021"))
	second := h.to(t, "-700", 1, "sendPhoto")
	h.press(group, approver+1, find(t, second, "Request this"), second.MessageID)
	if got := h.to(t, "-700", 1, "sendMessage").Params["text"]; !strings.Contains(got, "already requested") {
		t.Errorf("%q", got)
	}
	watchers, err := h.requests.Store().Watchers(context.Background(), 1)
	if err != nil || len(watchers) != 1 || watchers[0].ChatID != group {
		t.Fatalf("%+v, %v", watchers, err)
	}

	// Declining tells both, and offers a reason.
	h.press(approver, approver, find(t, card, "Decline"), card.MessageID)
	edit := h.to(t, "500", 1, "editMessageCaption")
	find(t, edit, "without a reason")
	reply := message(approver, approver, "too long <b>")
	reply.Message.ReplyToMessage = &models.Message{ID: card.MessageID, From: &models.User{ID: faketg.BotID}}
	h.tg.Push(reply)
	h.waitState(t, 1, request.Declined)
	for _, chat := range []string{"600", "-700"} {
		n := 2
		got := h.to(t, chat, n, "sendMessage").Params["text"]
		if !strings.Contains(got, "not approved: too long &lt;b&gt;") {
			t.Errorf("%s: %q", chat, got)
		}
	}
	if len(h.arr.Calls("add_media")) != 0 {
		t.Error("a declined request was added")
	}
}

func TestApproverRequestingGetsOneCard(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(approver, approver, "/movie Dune 2021"))
	card := h.to(t, "500", 1, "sendPhoto")
	find(t, card, "Not this one")
	h.press(approver, approver, find(t, card, "movies"), card.MessageID)
	edit := h.to(t, "500", 1, "editMessageCaption")
	h.press(approver, approver, find(t, edit, "Approve"), card.MessageID)
	h.waitState(t, 1, request.Searching)
	time.Sleep(200 * time.Millisecond)
	if n := len(h.tg.Calls("sendPhoto", "sendMessage")); n != 1 {
		t.Errorf("%d messages, want only the card: %+v", n, h.tg.Calls("sendPhoto", "sendMessage"))
	}
}

func TestNotThisOneShowsTheNext(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	card := h.to(t, "600", 1, "sendPhoto")
	h.press(member, member, find(t, card, "Not this one"), card.MessageID)
	next := h.to(t, "600", 1, "sendMessage")
	if !strings.Contains(next.Params["text"], "(1984)") {
		t.Errorf("%s", next.Params["text"])
	}
	h.waitState(t, 1, request.Cancelled)
	h.press(member, member, find(t, next, "Not this one"), next.MessageID)
	if got := h.to(t, "600", 2, "sendMessage").Params["text"]; !strings.Contains(got, "no other results") {
		t.Errorf("%q", got)
	}
}

func TestCancelAndPending(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(approver, approver, "/pending"))
	if got := h.to(t, "500", 1, "sendMessage").Params["text"]; !strings.Contains(got, "Nothing is waiting") {
		t.Errorf("%q", got)
	}
	h.ask(t, member, member, 1)
	h.tg.Push(message(approver, approver, "/pending"))
	h.to(t, "500", 2, "sendPhoto")

	h.tg.Push(message(member, member, "/cancel"))
	list := h.to(t, "600", 2, "sendMessage")
	h.press(member, member, find(t, list, "Dune"), list.MessageID)
	h.waitState(t, 1, request.Cancelled)
}

func TestExpiredRequestAndButton(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"movies"}
	card := h.ask(t, member, member, 1)
	approve := find(t, card, "Approve")

	later := time.Now().Add(73 * time.Hour)
	h.requests.Store().SetClock(func() time.Time { return later })
	h.press(approver, approver, approve, card.MessageID)
	answers := h.wait(t, 2, "answerCallbackQuery")
	if !strings.Contains(answers[1].Params["text"], "expired") {
		t.Errorf("%+v", answers[1].Params)
	}
	if err := h.requests.Expire(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, 1, request.Expired)
	if got := h.to(t, "600", 2, "sendMessage").Params["text"]; !strings.Contains(got, "expired") {
		t.Errorf("%q", got)
	}
	if len(h.arr.Calls("add_media")) != 0 {
		t.Error("expired requests are not added")
	}
}

func TestRefusedAddOffersRetry(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"movies"}
	card := h.ask(t, member, member, 1)
	h.arr.Lock(func() { h.arr.ReadOnly = true })
	h.press(approver, approver, find(t, card, "Approve"), card.MessageID)
	h.waitState(t, 1, request.Failed)

	if got := h.to(t, "500", 1, "sendMessage").Params["text"]; !strings.Contains(got, "permission denied") {
		t.Errorf("approver: %q", got)
	}
	if got := h.to(t, "600", 2, "sendMessage").Params["text"]; !strings.Contains(got, "problem") || strings.Contains(got, "permission") {
		t.Errorf("requester: %q", got)
	}
	edit := h.to(t, "500", 1, "editMessageCaption")
	h.arr.Lock(func() { h.arr.ReadOnly = false })
	h.press(approver, approver, find(t, edit, "Retry"), card.MessageID)
	h.waitState(t, 1, request.Searching)
	if n := len(h.arr.Applied("add_media")); n != 1 {
		t.Errorf("added %d times", n)
	}
}
