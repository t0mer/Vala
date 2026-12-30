package telegram

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/test/fakearr"
	"github.com/t0mer/vala/test/faketg"
)

type harness struct {
	tg       *faketg.Server
	arr      *fakearr.Server
	store    *store.Store
	cfg      *config.Config
	requests *request.Service
	svc      *Service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{tg: faketg.New(t), arr: fakearr.New(t)}
	cfg := testConfig(t)
	cfg.LabelsMovies = []string{"movies", "kids-movies"}
	cfg.LabelsShows = []string{"shows"}
	cfg.Location = time.UTC
	db, err := store.Open(context.Background(), cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h.store = db
	client := arr.New(h.arr.URL, fakearr.Token)
	t.Cleanup(func() { _ = client.Close() })
	h.arr.Catalog = []fakearr.Title{
		{Kind: arr.Movie, Title: "Dune", Year: 2021, IDs: arr.IDs{TMDB: 438631, IMDB: "tt1160419"},
			Poster: "https://image.tmdb.org/t/p/w342/dune.jpg", Genres: []string{"Science Fiction"}, Runtime: 155},
		{Kind: arr.Movie, Title: "Dune", Year: 1984, IDs: arr.IDs{TMDB: 841}},
		{Kind: arr.Series, Title: "Severance", Year: 2022, IDs: arr.IDs{TVDB: 371980}, Poster: "https://evil.example/x.jpg"},
	}
	cfg.RequestExpiry, cfg.MinFreeGB = 72*time.Hour, 50
	h.cfg = cfg
	h.requests = request.NewService(cfg, db, request.Catalog{Arr: client}, slog.New(slog.DiscardHandler))
	cfg.ProgressInterval = 15 * time.Second
	h.svc, _ = startService(t, Options{Config: cfg, Requests: h.requests}, h.tg)
	// Tests change the settings; the startup check must have read them first.
	select {
	case <-h.svc.checked:
	case <-time.After(5 * time.Second):
		t.Fatal("the setup was not checked")
	}
	return h
}

// wait returns the calls of the methods once there are at least n.
func (h *harness) wait(t *testing.T, n int, methods ...string) []faketg.Call {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		calls := h.tg.Calls(methods...)
		if len(calls) >= n {
			return calls
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited for %d %v, got %+v\nall: %+v", n, methods, calls, h.tg.Calls())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type button struct{ Text, Data string }

func buttons(t *testing.T, c faketg.Call) []button {
	t.Helper()
	var markup models.InlineKeyboardMarkup
	if err := json.Unmarshal([]byte(c.Params["reply_markup"]), &markup); err != nil {
		t.Fatalf("no keyboard in %+v: %v", c, err)
	}
	var out []button
	for _, row := range markup.InlineKeyboard {
		for _, b := range row {
			out = append(out, button{b.Text, b.CallbackData})
		}
	}
	return out
}

// press presses a button under a message in chat.
func (h *harness) press(chat, user int64, data string, messageID int) {
	kind := models.ChatTypePrivate
	if chat < 0 {
		kind = models.ChatTypeSupergroup
	}
	h.tg.Push(&models.Update{CallbackQuery: &models.CallbackQuery{
		ID: "cb", From: models.User{ID: user}, Data: data,
		Message: models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage,
			Message: &models.Message{ID: messageID, Date: 1, Chat: models.Chat{ID: chat, Type: kind}}},
	}})
}

func TestMovieCardWithPoster(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	card := h.wait(t, 1, "sendPhoto")[0]
	if card.Params["photo"] != "https://image.tmdb.org/t/p/w342/dune.jpg" {
		t.Errorf("photo = %q", card.Params["photo"])
	}
	for _, want := range []string{"Dune", "(2021)", "Science Fiction", "155 min", "Not there yet", "imdb.com/title/tt1160419"} {
		if !strings.Contains(card.Params["caption"], want) {
			t.Errorf("caption lacks %q:\n%s", want, card.Params["caption"])
		}
	}
}

func TestChoicesAreButtonsOnlyTheRequesterCanPress(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(group, member, "/movie@"+faketg.Username+" Dune"))
	ask := h.wait(t, 1, "sendMessage")[0]
	choices := buttons(t, ask)
	if len(choices) != 2 || !strings.Contains(choices[1].Text, "1984") {
		t.Fatalf("%+v", choices)
	}
	for _, c := range choices {
		if len(c.Data) > 64 {
			t.Errorf("callback data too long: %q", c.Data)
		}
	}

	h.press(group, approver, choices[0].Data, ask.MessageID)
	got := h.wait(t, 1, "answerCallbackQuery")
	if !strings.Contains(got[0].Params["text"], "Only the person") {
		t.Errorf("%+v", got[0].Params)
	}
	h.press(group, member, "bogus", ask.MessageID)
	got = h.wait(t, 2, "answerCallbackQuery")
	if !strings.Contains(got[1].Params["text"], "expired") {
		t.Errorf("%+v", got[1].Params)
	}
	if n := len(h.tg.Calls("sendPhoto")); n != 0 {
		t.Fatalf("%d cards for refused presses", n)
	}
	h.press(group, member, choices[0].Data, ask.MessageID)
	h.wait(t, 1, "sendPhoto")
}

func TestStatesAndFailures(t *testing.T) {
	h := newHarness(t)
	h.arr.Lock(func() {
		h.arr.Items = []*fakearr.Item{{Title: h.arr.Catalog[0], ID: 3, HasFile: true, Quality: "Bluray-1080p", SizeBytes: 8 << 30}}
	})
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	card := h.wait(t, 1, "sendPhoto")[0]
	for _, want := range []string{"Already there", "Bluray-1080p", "8.0 GB"} {
		if !strings.Contains(card.Params["caption"], want) {
			t.Errorf("caption lacks %q:\n%s", want, card.Params["caption"])
		}
	}

	// A poster from another host is not sent.
	h.tg.Push(message(member, member, "/show Severance"))
	text := h.wait(t, 1, "sendMessage")[0].Params["text"]
	if !strings.Contains(text, "Severance") || !strings.Contains(text, "Not there yet") {
		t.Errorf("%s", text)
	}

	h.arr.Lock(func() { h.arr.Degraded = []string{"radarr"} })
	h.tg.Push(message(member, member, "/movie Heat"))
	text = h.wait(t, 2, "sendMessage")[1].Params["text"]
	if !strings.Contains(text, "could not complete the check") {
		t.Errorf("an outage must not read as not found: %s", text)
	}

	h.arr.Lock(func() { h.arr.Degraded, h.arr.Down = nil, true })
	h.tg.Push(message(member, member, "/movie Heat"))
	text = h.wait(t, 3, "sendMessage")[2].Params["text"]
	if !strings.Contains(text, "cannot reach") {
		t.Errorf("%s", text)
	}
}

func TestRejectedPosterFallsBackToText(t *testing.T) {
	h := newHarness(t)
	h.tg.Fail("sendPhoto", faketg.Error{Code: 400, Description: "Bad Request: wrong file identifier"})
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	if text := h.wait(t, 1, "sendMessage")[0].Params["text"]; !strings.Contains(text, "Dune") {
		t.Errorf("%s", text)
	}
}

func TestTrackedAndDownloadingCards(t *testing.T) {
	h := newHarness(t)
	h.arr.Lock(func() {
		h.arr.Items = []*fakearr.Item{{Title: h.arr.Catalog[0], ID: 3, Monitored: true, AddedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}}
	})
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	card := h.wait(t, 1, "sendPhoto")[0]
	if !strings.Contains(card.Params["caption"], "Being looked for since 01.12.2026") || card.Params["photo"] == "" {
		t.Errorf("%+v", card.Params)
	}

	eta := int64(1080)
	h.arr.Lock(func() {
		h.arr.Queue = []arr.QueueItem{{Service: arr.Radarr, ID: "1", MediaID: "3", DownloadID: "AB", Status: "downloading",
			SizeBytes: 5 << 30, RemainingBytes: 2 << 30, ETASeconds: &eta}}
	})
	h.tg.Push(message(member, member, "/movie Dune 2021"))
	card = h.wait(t, 2, "sendPhoto")[1]
	for _, want := range []string{"Downloading", "▓▓▓▓▓▓░░░░ 60%", "3.0 of 5.0 GB", "about 18 min left"} {
		if !strings.Contains(card.Params["caption"], want) {
			t.Errorf("caption lacks %q:\n%s", want, card.Params["caption"])
		}
	}
}
