package telegram

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/internal/tracker"
	"github.com/t0mer/vala/test/faketg"
)

func TestMessageToReady(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.cfg.LabelsMovies = []string{"movies"}
	card := h.ask(t, member, member, 1)
	h.press(approver, approver, find(t, card, "Approve"), card.MessageID)
	h.waitState(t, 1, request.Searching)

	tr := tracker.New(h.cfg, h.requests, h.svc, h.svc.log)
	r, _ := h.requests.Store().Request(ctx, 1)
	h.arr.Lock(func() {
		h.arr.Queue = []arr.QueueItem{{Service: arr.Radarr, ID: "1", MediaID: r.ItemID, DownloadID: "AB", Status: "downloading", SizeBytes: 5 << 30, RemainingBytes: 2 << 30}}
	})
	tr.Tick(ctx)
	progress := h.to(t, "600", 3, "sendMessage")
	if !strings.Contains(progress.Params["text"], "▓▓▓▓▓▓░░░░ 60%") {
		t.Fatalf("%q", progress.Params["text"])
	}

	// Nothing changed, nothing edited.
	time.Sleep(1100 * time.Millisecond)
	tr.Tick(ctx)
	if n := len(h.tg.Calls("editMessageText")); n != 0 {
		t.Fatalf("%d edits without a change", n)
	}

	h.arr.Lock(func() { h.arr.Queue[0].RemainingBytes = 1 << 30 })
	tr.Tick(ctx)
	edit := h.to(t, "600", 1, "editMessageText")
	if !strings.Contains(edit.Params["text"], "80%") || edit.Params["message_id"] != itoa(progress.MessageID) {
		t.Fatalf("%+v", edit.Params)
	}

	h.arr.Lock(func() { h.arr.Queue, h.arr.Items[0].HasFile = nil, true })
	time.Sleep(1100 * time.Millisecond)
	tr.Tick(ctx)
	last := h.to(t, "600", 2, "editMessageText")
	if !strings.Contains(last.Params["text"], "Ready") {
		t.Errorf("%q", last.Params["text"])
	}
	ready := h.to(t, "600", 2, "sendPhoto")
	if !strings.Contains(ready.Params["caption"], "is ready") {
		t.Errorf("%q", ready.Params["caption"])
	}
}

// downloading is a stored request whose progress can be shown.
func (h *harness) downloading(t *testing.T, chat int64) store.Request {
	t.Helper()
	r, err := h.requests.Store().CreateRequest(context.Background(), store.Request{
		State: request.Fetching, Title: "Dune", Year: 2021, Service: arr.Radarr, ExternalID: int(chat), Lang: "en",
		RequesterChat: chat, Media: `{"kind":"movie","title":"Dune"}`, ApprovedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (h *harness) show(t *testing.T, id int64, percent int64) {
	t.Helper()
	r, err := h.requests.Store().Request(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Progress(context.Background(), []tracker.Update{{Request: r, View: tracker.View{
		Progress: arr.Progress{Phase: arr.PhaseDownloading, Downloads: 1, Sized: true, Size: 100, Remaining: 100 - percent, ETA: -1},
	}}})
}

// clock lets the edit limit be stepped.
func (h *harness) clock() func(time.Duration) {
	now := time.Now()
	h.svc.edits.now = func() time.Time { return now }
	return func(d time.Duration) { now = now.Add(d) }
}

func TestProgressEditRules(t *testing.T) {
	h := newHarness(t)
	advance := h.clock()
	r := h.downloading(t, member)

	h.show(t, r.ID, 10)
	h.show(t, r.ID, 20) // too soon after the first
	advance(2 * time.Second)
	h.show(t, r.ID, 30)
	if sends, edits := len(h.tg.Calls("sendMessage")), len(h.tg.Calls("editMessageText")); sends != 1 || edits != 1 {
		t.Fatalf("%d sends, %d edits", sends, edits)
	}

	// Too many requests: wait as told, and drop what was missed.
	h.tg.Fail("editMessageText", faketg.Error{Code: 429, Description: "Too Many Requests", RetryAfter: 30})
	advance(2 * time.Second)
	h.show(t, r.ID, 40)
	advance(10 * time.Second)
	h.show(t, r.ID, 50)
	if n := len(h.tg.Calls("editMessageText")); n != 2 {
		t.Fatalf("%d edits during the pause", n)
	}
	advance(30 * time.Second)
	h.show(t, r.ID, 60)
	edits := h.tg.Calls("editMessageText")
	if len(edits) != 3 || !strings.Contains(edits[2].Params["text"], "60%") {
		t.Fatalf("%+v", edits)
	}

	// "Not modified" is success; a deleted message ends the updates.
	h.tg.Fail("editMessageText", faketg.Error{Code: 400, Description: "Bad Request: message is not modified"})
	advance(2 * time.Second)
	h.show(t, r.ID, 70)
	got, _ := h.requests.Store().Request(context.Background(), r.ID)
	if got.ProgressOff || !strings.Contains(got.ProgressText, "70%") {
		t.Fatalf("%+v", got)
	}
	h.tg.Fail("editMessageText", faketg.Error{Code: 400, Description: "Bad Request: message to edit not found"})
	advance(2 * time.Second)
	h.show(t, r.ID, 80)
	advance(2 * time.Second)
	h.show(t, r.ID, 90)
	if sends, edits := len(h.tg.Calls("sendMessage")), len(h.tg.Calls("editMessageText")); sends != 1 || edits != 5 {
		t.Fatalf("after deletion: %d sends, %d edits", sends, edits)
	}
}

func TestGroupEditLimit(t *testing.T) {
	h := newHarness(t)
	advance := h.clock()
	r := h.downloading(t, group)
	for i := range int64(20) {
		h.show(t, r.ID, i+1)
		advance(2 * time.Second)
	}
	if n := len(h.tg.Calls("sendMessage", "editMessageText")); n != 10 {
		t.Errorf("%d messages in 40 seconds to a group", n)
	}
}

func TestRestartContinuesTheSameMessage(t *testing.T) {
	h := newHarness(t)
	r := h.downloading(t, member)
	h.show(t, r.ID, 10)

	h.svc.edits = newEditLimit(time.Now) // as a new process would start
	h.show(t, r.ID, 20)
	if sends, edits := len(h.tg.Calls("sendMessage")), len(h.tg.Calls("editMessageText")); sends != 1 || edits != 1 {
		t.Errorf("%d sends, %d edits", sends, edits)
	}
}

func TestProgressCanBeTurnedOff(t *testing.T) {
	h := newHarness(t)
	h.cfg.ProgressInterval = 0
	r := h.downloading(t, member)
	h.show(t, r.ID, 10)
	if n := len(h.tg.Calls("sendMessage")); n != 0 {
		t.Errorf("%d messages", n)
	}
}

func TestStatus(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(member, member, "/status"))
	if got := h.to(t, "600", 1, "sendMessage").Params["text"]; !strings.Contains(got, "no active requests") {
		t.Errorf("%q", got)
	}
	r := h.downloading(t, member)
	if _, err := h.requests.Store().Update(context.Background(), r.ID, []string{r.State}, func(r *store.Request) (store.Change, error) {
		r.ItemID = "3"
		return store.Change{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h.arr.Lock(func() {
		h.arr.Queue = []arr.QueueItem{{Service: arr.Radarr, ID: "1", MediaID: "3", DownloadID: "AB", Status: "downloading", SizeBytes: 100, RemainingBytes: 50}}
	})
	h.tg.Push(message(member, member, "/status"))
	got := h.to(t, "600", 2, "sendMessage").Params["text"]
	if !strings.Contains(got, "Dune") || !strings.Contains(got, "50%") {
		t.Errorf("%q", got)
	}
	// Another chat sees nothing of it; the approver sees all.
	h.tg.Push(message(group, member, "/status"))
	if got := h.to(t, "-700", 1, "sendMessage").Params["text"]; strings.Contains(got, "Dune") {
		t.Errorf("leak: %q", got)
	}
	h.tg.Push(message(approver, approver, "/status"))
	if got := h.to(t, "500", 1, "sendMessage").Params["text"]; !strings.Contains(got, "Dune") {
		t.Errorf("%q", got)
	}
}
