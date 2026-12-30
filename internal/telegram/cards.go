package telegram

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
)

const (
	// captionLimit is Telegram's limit for a caption, counted after parsing.
	captionLimit = 1024
	textLimit    = 4096
)

// Posters are sent by URL, and only from these hosts.
var posterHosts = map[string]bool{"image.tmdb.org": true, "artworks.thetvdb.com": true}

func posterURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !posterHosts[u.Host] {
		return ""
	}
	return raw
}

// visible counts characters the way Telegram does, in UTF-16 units.
func visible(s string) int { return len(utf16.Encode([]rune(s))) }

// cut shortens s to at most n units, on a word boundary when it can.
func cut(s string, n int) string {
	if visible(s) <= n {
		return s
	}
	if n <= 1 {
		return ""
	}
	runes := []rune(s)
	for len(runes) > 0 && visible(string(runes)) > n-1 {
		runes = runes[:len(runes)-1]
	}
	out := string(runes)
	if i := strings.LastIndexByte(out, ' '); i > len(out)/2 {
		out = out[:i]
	}
	return out + "…"
}

// block is one paragraph of a card, as HTML and as the text it shows.
type block struct{ html, plain string }

func plain(s string) block { return block{html.EscapeString(s), s} }

// title is the name and year, isolated so that mixed directions read well.
func titleBlock(m request.Media) block {
	name := i18n.Isolate(cut(m.Title, 200))
	year := ""
	if m.Year > 0 {
		year = " (" + strconv.Itoa(m.Year) + ")"
	}
	return block{"<b>" + html.EscapeString(name) + "</b>" + year, name + year}
}

func factsLine(lang string, m request.Media) string {
	var facts []string
	if len(m.Genres) > 0 {
		facts = append(facts, i18n.Isolate(cut(strings.Join(m.Genres[:min(len(m.Genres), 3)], ", "), 80)))
	}
	if m.Kind == arr.Series {
		facts = append(facts, i18n.T(lang, "kind_series"))
		if m.Seasons > 0 {
			facts = append(facts, i18n.T(lang, "seasons", "count", m.Seasons))
		}
	} else if m.Runtime > 0 {
		facts = append(facts, i18n.T(lang, "minutes", "count", m.Runtime))
	}
	return strings.Join(facts, " · ")
}

func ratingsLine(m request.Media) string {
	var parts []string
	for _, source := range []struct{ key, name string }{{"imdb", "IMDb"}, {"tmdb", "TMDB"}, {"tvdb", "TVDB"}} {
		if v := m.Ratings[source.key]; v > 0 {
			parts = append(parts, fmt.Sprintf("%s %.1f", source.name, v))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "⭐ " + strings.Join(parts, " · ")
}

func linksBlock(m request.Media) block {
	var links, names []string
	for _, l := range []struct{ url, name, host string }{
		{m.TMDBLink, "TMDB", "www.themoviedb.org"}, {m.IMDBLink, "IMDb", "www.imdb.com"},
	} {
		if u, err := url.Parse(l.url); err == nil && u.Scheme == "https" && u.Host == l.host {
			links = append(links, `<a href="`+html.EscapeString(l.url)+`">`+l.name+`</a>`)
			names = append(names, l.name)
		}
	}
	return block{strings.Join(links, " · "), strings.Join(names, " · ")}
}

// renderCard builds the HTML of a card. The synopsis is cut to fit limit; the
// title and the state never are.
func renderCard(lang string, m request.Media, state []block, limit int) string {
	head := []block{titleBlock(m)}
	for _, line := range []string{factsLine(lang, m), ratingsLine(m)} {
		if line != "" {
			head = append(head, plain(line))
		}
	}
	links := linksBlock(m)

	used := 0
	for _, b := range append(append(append([]block{}, head...), state...), links) {
		used += visible(b.plain) + 2
	}

	var out []string
	for _, b := range head {
		out = append(out, b.html)
	}
	if synopsis := cut(m.Overview, limit-used-2); synopsis != "" {
		out = append(out, "", html.EscapeString(synopsis))
	}
	if len(state) > 0 {
		out = append(out, "")
		for _, b := range state {
			out = append(out, b.html)
		}
	}
	if links.html != "" {
		out = append(out, "", links.html)
	}
	return strings.Join(out, "\n")
}

func itoa(n int) string { return strconv.Itoa(n) }

func size(bytes int64) string {
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}

// statusBlocks say where the title stands.
func (s *Service) statusBlocks(lang string, st request.Status) []block {
	line := func(key string, args ...any) block {
		text := i18n.T(lang, key, args...)
		return block{html.EscapeString(text), text}
	}
	switch st.State {
	case request.Available:
		out := []block{line("state_available")}
		var details []string
		if st.Quality != "" {
			details = append(details, st.Quality)
		}
		if st.SizeBytes > 0 {
			details = append(details, size(st.SizeBytes))
		}
		if len(details) > 0 {
			out = append(out, plain(strings.Join(details, " · ")))
		}
		return out
	case request.ProbablyAvailable:
		return []block{line("state_probably")}
	case request.Partial:
		out := []block{line("state_partial")}
		for _, season := range st.Seasons {
			if season.Season > 0 && len(out) <= 15 {
				out = append(out, line("season_line", "season", season.Season, "have", season.OnDisk, "aired", season.Aired))
			}
		}
		return out
	case request.Downloading:
		return []block{line("state_downloading"), plain(progressLine(lang, st.Progress))}
	case request.Tracked:
		if !st.Since.IsZero() {
			return []block{line("state_tracked_since", "date", st.Since.In(s.cfg.Location).Format("02.01.2006"))}
		}
		return []block{line("state_tracked")}
	default:
		return []block{line("state_missing")}
	}
}

// sendCard sends a card and returns its message id.
func (s *Service) sendCard(ctx context.Context, chatID int64, lang string, m request.Media, state []block, keyboard models.ReplyMarkup) (int, error) {
	id, _, err := s.sendCardAs(ctx, chatID, lang, m, state, keyboard)
	return id, err
}

// sendCardAs sends the poster with the text as its caption, or the text alone
// when there is no usable poster. photo reports which of the two it sent.
func (s *Service) sendCardAs(ctx context.Context, chatID int64, lang string, m request.Media, state []block, keyboard models.ReplyMarkup) (messageID int, photo bool, err error) {
	if poster := posterURL(m.Poster); poster != "" {
		msg, err := s.api.SendPhoto(ctx, &bot.SendPhotoParams{
			ChatID:      chatID,
			Photo:       &models.InputFileString{Data: poster},
			Caption:     renderCard(lang, m, state, captionLimit),
			ParseMode:   models.ParseModeHTML,
			ReplyMarkup: keyboard,
		})
		if err == nil {
			return msg.ID, true, nil
		}
		s.log.Warn("poster rejected", "chat_id", chatID, "error", err)
	}
	msg, err := s.api.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:      chatID,
		Text:        renderCard(lang, m, state, textLimit),
		ParseMode:   models.ParseModeHTML,
		ReplyMarkup: keyboard,
	})
	if err != nil {
		return 0, false, err
	}
	return msg.ID, false, nil
}
