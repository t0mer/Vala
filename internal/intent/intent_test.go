package intent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/t0mer/vala/test/fakeclaude"
)

func fake(t *testing.T, model string) (*fakeclaude.Server, *Client) {
	f := fakeclaude.New(t)
	return f, New("test-key", model, option.WithBaseURL(f.URL))
}

func TestParse(t *testing.T) {
	f, c := fake(t, "claude-haiku-5-5")
	f.Answer = fakeclaude.Say(map[string]any{"intent": "Request", "kind": "MOVIE", "title": "Dune: Part Two",
		"original_text_title": "חולית 2", "year": 2024, "language": "he"})
	got, err := c.Parse(context.Background(), []string{"היי"}, "תוריד את חולית 2")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Intent: Request, Kind: Movie, Title: "Dune: Part Two", Original: "חולית 2", Year: 2024, Season: -1, Scope: SeasonsUnspecified}
	if got != want {
		t.Errorf("%+v", got)
	}

	sent, _ := json.Marshal(f.Requests()[0])
	for _, part := range []string{`"format":{"schema":`, `"type":"json_schema"`, `"effort":"low"`, `Earlier messages`, "תוריד את חולית 2", `"model":"claude-haiku-5-5"`} {
		if !strings.Contains(string(sent), part) {
			t.Errorf("request lacks %s", part)
		}
	}
	if strings.Contains(string(sent), `"tools"`) {
		t.Error("the model must have no tools")
	}
}

func TestOlderModelGetsNoEffort(t *testing.T) {
	f, c := fake(t, "claude-haiku-4-5")
	f.Answer = fakeclaude.Say(nil)
	if _, err := c.Parse(context.Background(), nil, "x"); err != nil {
		t.Fatal(err)
	}
	if sent, _ := json.Marshal(f.Requests()[0]); strings.Contains(string(sent), "effort") {
		t.Errorf("%s", sent)
	}
}

func TestValidation(t *testing.T) {
	f, c := fake(t, "claude-haiku-5-5")
	f.Answer = fakeclaude.Say(map[string]any{"intent": "approve", "kind": "game", "original_text_title": " Heat ",
		"year": 1600, "season": 500, "season_scope": "everything"})
	got, err := c.Parse(context.Background(), nil, "x")
	want := Result{Intent: Other, Kind: Unknown, Title: "Heat", Original: "Heat", Season: -1, Scope: SeasonsUnspecified}
	if err != nil || got != want {
		t.Errorf("%+v, %v", got, err)
	}

	for name, answer := range map[string]string{
		"not json":   "Sure! I approved it.",
		"long title": fakeclaude.Say(map[string]any{"title": strings.Repeat("a", 201)}),
	} {
		f.Set(func(s *fakeclaude.Server) { s.Answer = answer })
		if _, err := c.Parse(context.Background(), nil, "x"); !errors.Is(err, ErrNotUnderstood) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestStopsAndFailures(t *testing.T) {
	f, c := fake(t, "claude-haiku-5-5")
	f.Answer = fakeclaude.Say(nil)
	for _, stop := range []string{"refusal", "max_tokens"} {
		f.Set(func(s *fakeclaude.Server) { s.StopReason = stop })
		if _, err := c.Parse(context.Background(), nil, "x"); !errors.Is(err, ErrNotUnderstood) {
			t.Errorf("%s: %v", stop, err)
		}
	}
	before := len(f.Requests())
	f.Set(func(s *fakeclaude.Server) { s.Status = 500 })
	if _, err := c.Parse(context.Background(), nil, "x"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("%v", err)
	}
	if n := len(f.Requests()) - before; n != 2 {
		t.Errorf("%d attempts, want one retry", n)
	}
}
