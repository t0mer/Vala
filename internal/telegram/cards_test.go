package telegram

import (
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
)

var tags = regexp.MustCompile(`<[^>]*>`)

func shown(s string) string { return html.UnescapeString(tags.ReplaceAllString(s, "")) }

func TestCardFitsTheCaptionAndKeepsTitleAndState(t *testing.T) {
	m := request.Media{Kind: "movie", Title: "Long <i>& Winding</i>", Year: 2020,
		Overview: strings.Repeat("A very long synopsis 🎬. ", 200)}
	state := []block{plain("Not there yet")}
	out := renderCard(i18n.En, m, state, captionLimit)
	if n := visible(shown(out)); n > captionLimit {
		t.Errorf("%d units", n)
	}
	for _, want := range []string{"Long &lt;i&gt;&amp; Winding&lt;/i&gt;", "(2020)", "Not there yet", "…"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q", want)
		}
	}
}

func TestPosterHosts(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://image.tmdb.org/t/p/w342/a.jpg":      true,
		"https://artworks.thetvdb.com/banners/a.jpg": true,
		"http://image.tmdb.org/a.jpg":                false,
		"https://image.tmdb.org.evil.example/a.jpg":  false,
		"https://evil.example@image.tmdb.org/a.jpg":  false,
		"file:///etc/passwd":                         false,
	} {
		if (posterURL(url) != "") != ok {
			t.Errorf("%s: %v", url, !ok)
		}
	}
}
