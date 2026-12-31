package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/test/fakearr"
)

// An exact title does not hide the other results: the person picks.
func TestSeveralResultsAreListed(t *testing.T) {
	for _, tc := range []struct{ command, kind string }{{"/movie", arr.Movie}, {"/show", arr.Series}} {
		h := newHarness(t)
		h.arr.Catalog = nil
		titles := []string{"Zorbo Returns", "Zorbo", "Zorbo Forever", "Zorbo 4", "Zorbo 5", "Zorbo 6", "Zorbo 7"}
		for i, title := range titles {
			ids := arr.IDs{TMDB: 100 + i}
			if tc.kind == arr.Series {
				ids = arr.IDs{TVDB: 100 + i}
			}
			h.arr.Catalog = append(h.arr.Catalog, fakearr.Title{Kind: tc.kind, Title: title, Year: 2000 + i, IDs: ids})
		}
		h.tg.Push(message(member, member, tc.command+" Zorbo"))
		choices := buttons(t, h.wait(t, 1, "sendMessage")[0])
		if len(choices) != len(titles) {
			t.Fatalf("%s: got %d choices, want %d", tc.command, len(choices), len(titles))
		}
		// The title that was typed comes first.
		if !strings.Contains(choices[0].Text, "(2001)") {
			t.Errorf("%s: first choice = %q", tc.command, choices[0].Text)
		}
	}
}

func TestTheListLeavesOutAKindThatIsOff(t *testing.T) {
	h := newHarness(t)
	h.cfg.LabelsShows = nil
	h.arr.Catalog = []fakearr.Title{
		{Kind: arr.Movie, Title: "Zorbo", Year: 2001, IDs: arr.IDs{TMDB: 1}},
		{Kind: arr.Movie, Title: "Zorbo 2", Year: 2002, IDs: arr.IDs{TMDB: 2}},
		{Kind: arr.Series, Title: "Zorbo", Year: 2003, IDs: arr.IDs{TVDB: 3}},
	}
	h.svc.search(context.Background(), asked{chatID: member, userID: member, lang: "en"}, request.Query{Title: "Zorbo"})
	if choices := buttons(t, h.wait(t, 1, "sendMessage")[0]); len(choices) != 2 {
		t.Errorf("choices = %+v", choices)
	}
}
