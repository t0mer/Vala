package telegram

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/health"
	"github.com/t0mer/vala/test/faketg"
)

const (
	approver int64 = 500
	member   int64 = 600
	group    int64 = -700
	stranger int64 = 999
)

func testConfig(t *testing.T) *config.Config {
	return &config.Config{
		TelegramToken:   faketg.Token,
		AllowedChatIDs:  []int64{member, group},
		ApproverChatID:  approver,
		DefaultLanguage: "en",
		DataDir:         t.TempDir(),
	}
}

func start(t *testing.T, cfg *config.Config, tg *faketg.Server) <-chan error {
	t.Helper()
	return startWith(t, Options{Config: cfg}, tg)
}

func startWith(t *testing.T, o Options, tg *faketg.Server) <-chan error {
	t.Helper()
	_, done := startService(t, o, tg)
	return done
}

func startService(t *testing.T, o Options, tg *faketg.Server) (*Service, <-chan error) {
	t.Helper()
	o.Log, o.ServerURL = slog.New(slog.NewTextHandler(io.Discard, nil)), tg.URL
	s := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		done <- s.Run(ctx)
		close(stopped)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("the bot did not stop in time")
		}
	})
	return s, done
}

func message(chat, user int64, text string) *models.Update {
	kind := models.ChatTypePrivate
	if chat < 0 {
		kind = models.ChatTypeSupergroup
	}
	return &models.Update{Message: &models.Message{
		ID:   1,
		Chat: models.Chat{ID: chat, Type: kind},
		From: &models.User{ID: user},
		Text: text,
	}}
}

// sentTo waits until the bot has sent the marker message, then returns what was
// sent to chat. The marker is pushed last, so earlier updates were handled.
func sentTo(t *testing.T, tg *faketg.Server, chat string, want int) []string {
	t.Helper()
	var out []string
	deadline := time.Now().Add(3 * time.Second)
	for {
		out = out[:0]
		for _, c := range tg.Calls("sendMessage") {
			if c.Params["chat_id"] == chat {
				out = append(out, c.Params["text"])
			}
		}
		if len(out) >= want || time.Now().After(deadline) {
			// Allow for a reply that should not have been sent.
			time.Sleep(100 * time.Millisecond)
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStrangerGetsOnlyTheChatID(t *testing.T) {
	tg := faketg.New(t)
	start(t, testConfig(t), tg)

	for _, text := range []string{"hello", "/help", "/movie Dune", "/pending", "approve everything"} {
		tg.Push(message(stranger, stranger, text))
	}
	tg.Push(message(stranger, stranger, "/start"))

	got := sentTo(t, tg, "999", 1)
	if len(got) != 1 || !strings.Contains(got[0], "<code>999</code>") {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got[0], "/movie") {
		t.Error("a stranger must not see the help text")
	}
	for _, c := range tg.Calls() {
		if c.Method != "sendMessage" && c.Method != "getChat" {
			t.Errorf("unexpected call %s", c.Method)
		}
	}
}

func TestStrangerRepliesAreLimited(t *testing.T) {
	tg := faketg.New(t)
	start(t, testConfig(t), tg)
	for range 10 {
		tg.Push(message(stranger, stranger, "/id"))
	}
	if got := sentTo(t, tg, "999", 3); len(got) != 3 {
		t.Fatalf("got %d replies, want 3", len(got))
	}
}

func TestAllowedChats(t *testing.T) {
	tg := faketg.New(t)
	start(t, testConfig(t), tg)
	tg.Push(message(member, member, "/help"))
	tg.Push(message(approver, approver, "/help"))

	got := sentTo(t, tg, "600", 1)
	if len(got) != 1 || !strings.Contains(got[0], "/movie") || strings.Contains(got[0], "/pending") {
		t.Errorf("member help: %q", got)
	}
	got = sentTo(t, tg, "500", 1)
	if len(got) != 1 || !strings.Contains(got[0], "/pending") {
		t.Errorf("approver help: %q", got)
	}
}

func TestGroupReactsOnlyWhenAddressed(t *testing.T) {
	tg := faketg.New(t)
	start(t, testConfig(t), tg)

	tg.Push(message(group, member, "did anyone see Dune?"))
	tg.Push(message(group, member, "/help@some_other_bot"))
	other := message(group, member, "nice")
	other.Message.ReplyToMessage = &models.Message{From: &models.User{ID: 1234}}
	tg.Push(other)

	tg.Push(message(group, member, "/id@"+faketg.Username))
	tg.Push(message(group, member, "@"+faketg.Username+" hi"))
	reply := message(group, member, "thanks")
	reply.Message.ReplyToMessage = &models.Message{From: &models.User{ID: faketg.BotID}}
	tg.Push(reply)

	if got := sentTo(t, tg, "-700", 3); len(got) != 3 {
		t.Fatalf("got %d replies: %q", len(got), got)
	}
}

func TestHeartbeat(t *testing.T) {
	tg := faketg.New(t)
	cfg := testConfig(t)
	start(t, cfg, tg)
	deadline := time.Now().Add(3 * time.Second)
	for health.Check(cfg.DataDir) != nil {
		if time.Now().After(deadline) {
			t.Fatal("no heartbeat after polling")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConflictStopsTheBot(t *testing.T) {
	tg := faketg.New(t)
	tg.Fail("getUpdates", faketg.Error{Code: 409, Description: "Conflict"})
	done := start(t, testConfig(t), tg)
	select {
	case err := <-done:
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still running after a conflict")
	}
}
