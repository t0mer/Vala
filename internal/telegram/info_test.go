package telegram

import (
	"strings"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/test/fakeclaude"
)

func TestUpcoming(t *testing.T) {
	h, f := withClaude(t)
	if got := h.say(t, "/upcoming", 1); !strings.Contains(got, "Nothing") {
		t.Errorf("%q", got)
	}
	soon := time.Now().Add(48 * time.Hour)
	h.arr.Lock(func() {
		h.arr.Calendar = []arr.CalendarItem{
			{Service: arr.Sonarr, Kind: "episode", SeriesTitle: "Severance <b>", Season: 3, Episode: 4, Date: soon.Add(time.Hour)},
			{Service: arr.Radarr, Kind: arr.Movie, Title: "Heat", Date: soon},
			{Service: "lidarr", Kind: "album", Title: "An Album", Date: soon},
		}
	})
	got := h.say(t, "/upcoming", 2)
	for _, want := range []string{"Heat", "S03E04", "Severance &lt;b&gt;"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if strings.Contains(got, "Album") || strings.Index(got, "Heat") > strings.Index(got, "Severance") {
		t.Errorf("%q", got)
	}

	// Free text reaches the same list.
	f.Set(func(s *fakeclaude.Server) { s.Answer = fakeclaude.Say(map[string]any{"intent": "upcoming"}) })
	if got := h.say(t, "what is coming?", 3); !strings.Contains(got, "Heat") {
		t.Errorf("%q", got)
	}

	// A silent service is not an empty calendar.
	h.arr.Lock(func() { h.arr.Calendar, h.arr.Degraded = nil, []string{arr.Radarr} })
	if got := h.say(t, "/upcoming", 4); strings.Contains(got, "Nothing") {
		t.Errorf("%q", got)
	}
}

func TestHealthIsForTheApprover(t *testing.T) {
	h := newHarness(t)
	h.tg.Push(message(member, member, "/health"))
	if got := h.to(t, "600", 1, "sendMessage").Params["text"]; strings.Contains(got, "radarr") {
		t.Errorf("leak: %q", got)
	}
	h.tg.Push(message(approver, approver, "/health"))
	got := h.to(t, "500", 1, "sendMessage").Params["text"]
	// kids-movies has no tag in the fake unless it is added there.
	for _, want := range []string{"radarr", "sonarr", "500 GB"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}
