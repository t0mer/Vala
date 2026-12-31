// Package request holds what Vala does with a title: finding it, checking
// whether it is there, and the life of a request for it.
package request

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/t0mer/vala/internal/arr"
)

// ErrDegraded means a service needed for the answer did not reply. It is never
// the same as "not found".
var ErrDegraded = errors.New("a service needed for the check did not answer")

var errOtherInstance = errors.New("the merged record is of another instance")

// Media is a title Vala can show and request.
type Media struct {
	Kind  string   `json:"kind"`
	Title string   `json:"title"`
	Year  int      `json:"year,omitempty"`
	IDs   arr.IDs  `json:"ids"`
	Ref   *arr.Ref `json:"ref,omitempty"`
	// Refs are the title's items in every instance that manages it.
	Refs     []arr.Ref `json:"refs,omitempty"`
	Poster   string    `json:"poster,omitempty"`
	Overview string    `json:"overview,omitempty"`
	Genres   []string  `json:"genres,omitempty"`
	Runtime  int       `json:"runtime,omitempty"`
	Seasons  int       `json:"seasons,omitempty"`
	TMDBLink string    `json:"tmdbLink,omitempty"`
	IMDBLink string    `json:"imdbLink,omitempty"`
	// Wanted is the season the person named, or zero.
	Wanted int `json:"wanted,omitempty"`
	// Alternatives are the other results, offered by "not this one".
	Alternatives []Media            `json:"alternatives,omitempty"`
	Ratings      map[string]float64 `json:"ratings,omitempty"`
}

// ExternalID is the id the *arr adds the title by: TMDB for films, TVDB for
// series.
func (m Media) ExternalID() int {
	if m.Kind == arr.Series {
		return m.IDs.TVDB
	}
	return m.IDs.TMDB
}

// Service is the *arr for the title.
func (m Media) Service() string { return ServiceFor(m.Kind) }

// ServiceFor returns the *arr for a kind.
func ServiceFor(kind string) string {
	if kind == arr.Series {
		return arr.Sonarr
	}
	return arr.Radarr
}

// The states of a title in the library.
const (
	Available         = "available"
	ProbablyAvailable = "probably_available"
	Partial           = "partial"
	Downloading       = "downloading"
	Tracked           = "tracked"
	Missing           = "missing"
)

// Status says where a title stands.
type Status struct {
	State     string
	Quality   string
	SizeBytes int64
	// Seasons are the counts of a managed series.
	Seasons  []arr.Season
	Progress arr.Progress
	// Since is when the *arr started looking, if known.
	Since time.Time
}

// Query is what somebody is looking for. An empty Kind means films and series.
type Query struct {
	Title string
	// Alternative is tried when Title finds nothing.
	Alternative string
	Year        int
	Kind        string
	// Season is the season the person named, or zero.
	Season int
}

// Found is the answer of a lookup.
type Found struct {
	// Exact is set when exactly one result matches the title and year.
	Exact *Media
	// All holds every usable result, best first.
	All []Media
}

// MaxChoices is how many results are offered at once.
const MaxChoices = 10

// Catalog looks titles up and checks whether they are there.
type Catalog struct {
	Arr *arr.Client
}

// Find looks the title up in the metadata databases.
func (c Catalog) Find(ctx context.Context, q Query) (Found, error) {
	found, err := c.find(ctx, q.Title, q.Year, q.Kind)
	alt := strings.TrimSpace(q.Alternative)
	if err == nil && len(found.All) == 0 && alt != "" && !strings.EqualFold(alt, q.Title) {
		return c.find(ctx, alt, q.Year, q.Kind)
	}
	return found, err
}

func (c Catalog) find(ctx context.Context, title string, year int, kind string) (Found, error) {
	query := title
	if year > 0 {
		query += " " + strconv.Itoa(year)
	}
	res, err := c.Arr.Discover(ctx, query, kind)
	if err != nil {
		return Found{}, err
	}

	var out Found
	managed := map[string][]arr.Ref{}
	for _, hit := range res.Items {
		m := Media{Kind: hit.Kind, IDs: hit.IDs}
		// An instance that manages a title gives its own id for it, and the
		// others give the outside one.
		if arr.TypeOf(hit.Service) == m.Service() && hit.ID != "" && hit.ID != strconv.Itoa(m.ExternalID()) {
			key := hit.Kind + ":" + strconv.Itoa(m.ExternalID())
			managed[key] = append(managed[key], arr.Ref{Service: hit.Service, ID: hit.ID})
		}
	}
	seen := map[string]bool{}
	for _, hit := range res.Items {
		if (hit.Kind != arr.Movie && hit.Kind != arr.Series) || (kind != "" && hit.Kind != kind) {
			continue
		}
		// TVDB puts the year into the title to tell remakes apart; it is
		// shown beside the title anyway.
		name := strings.TrimSuffix(hit.Title, " ("+strconv.Itoa(hit.Year)+")")
		m := Media{Kind: hit.Kind, Title: name, Year: hit.Year, IDs: hit.IDs, Ratings: hit.Ratings}
		if m.ExternalID() <= 0 {
			continue
		}
		key := m.Kind + ":" + strconv.Itoa(m.ExternalID())
		if seen[key] {
			continue
		}
		seen[key] = true
		if card := matchCard(res.Cards, hit); card != nil {
			m.addCard(*card)
		}
		m.Refs = managed[key]
		out.All = append(out.All, m)
	}

	if len(out.All) == 0 {
		needed := []string{arr.Radarr, arr.Sonarr}
		if kind != "" {
			needed = []string{ServiceFor(kind)}
		}
		if slices.ContainsFunc(needed, func(s string) bool { return Degraded(res.Degraded, s) }) {
			return out, ErrDegraded
		}
		return out, nil
	}

	var exact []int
	for i, m := range out.All {
		if normalize(m.Title) == normalize(title) && (year == 0 || m.Year == year) {
			exact = append(exact, i)
		}
	}
	if len(exact) == 1 {
		out.Exact = &out.All[exact[0]]
	}
	return out, nil
}

// matchCard finds a hit's card by its ref and ids, never by position.
func matchCard(cards []arr.Card, hit arr.Hit) *arr.Card {
	var byIDs *arr.Card
	for i := range cards {
		card := &cards[i]
		if card.Type != hit.Kind || !card.IDs.Overlaps(hit.IDs) {
			continue
		}
		if card.Ref != nil && card.Ref.Service == hit.Service && card.Ref.ID == hit.ID {
			return card
		}
		if byIDs == nil {
			byIDs = card
		}
	}
	return byIDs
}

func (m *Media) addCard(card arr.Card) {
	m.Ref = card.Ref
	m.Poster = card.Poster
	if card.Overview != "" {
		m.Overview = card.Overview
	}
	m.Genres = card.Genres
	m.Runtime = card.RuntimeMinutes
	m.Seasons = card.SeasonCount
	m.TMDBLink, m.IMDBLink = card.Links.TMDB, card.Links.IMDB
}

// Degraded reports whether the service, or any part or instance of it, is in
// the list.
func Degraded(list []string, service string) bool {
	return slices.ContainsFunc(list, func(id string) bool {
		return id == service || strings.HasPrefix(id, service+":") || strings.HasPrefix(id, service+"/")
	})
}

var mediaServers = []string{"jellyfin", "emby", "plex"}

func normalize(title string) string {
	title = strings.ReplaceAll(strings.ToLower(title), "&", " and ")
	return strings.Join(strings.FieldsFunc(title, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// Check says whether the title is there. It may fill in the title's ref and
// synopsis.
func (c Catalog) Check(ctx context.Context, m *Media) (Status, error) {
	res, err := c.Arr.Library(ctx, m.Title, m.Kind)
	if err != nil {
		return Status{}, err
	}
	down := Degraded(res.Degraded, m.Service())
	if refs := withHits(m.managed(), *m, res.Items); len(refs) > 0 {
		m.Refs = refs
		status, err := c.checkAll(ctx, m, refs)
		// An instance that did not answer may be the one with the file.
		if err == nil && down && status.State != Available {
			return Status{}, ErrDegraded
		}
		return status, err
	}
	if down || slices.ContainsFunc(mediaServers, func(s string) bool { return Degraded(res.Degraded, s) }) {
		return Status{}, ErrDegraded
	}
	for _, card := range res.Cards {
		if card.Type == m.Kind && card.IDs.Overlaps(m.IDs) {
			return Status{State: Available}, nil
		}
	}
	for _, hit := range res.Items {
		if hit.IDs.Overlaps(m.IDs) && (hit.Kind == m.Kind || hit.Kind == "item") {
			return Status{State: Available}, nil
		}
	}
	for _, card := range res.Cards {
		// A different known id means a different title of the same name.
		sameSource := (card.IDs.TMDB != 0 && m.IDs.TMDB != 0) || (card.IDs.TVDB != 0 && m.IDs.TVDB != 0)
		if card.Type == m.Kind && !sameSource && normalize(card.Title) == normalize(m.Title) && m.Year != 0 && card.Year == m.Year {
			return Status{State: ProbablyAvailable}, nil
		}
	}
	return Status{State: Missing}, nil
}

// managed lists the title's items, one for each instance that has it.
func (m Media) managed() []arr.Ref {
	refs := slices.Clone(m.Refs)
	if m.Ref != nil && !slices.Contains(refs, *m.Ref) {
		refs = append(refs, *m.Ref)
	}
	return refs
}

// The better of two instances' answers is the one further along.
var progressRank = map[string]int{Tracked: 1, Partial: 2, Downloading: 3, Available: 4}

// checkAll checks the title in every instance that has it, and leaves m.Ref on
// the one that is furthest along.
func (c Catalog) checkAll(ctx context.Context, m *Media, refs []arr.Ref) (Status, error) {
	var (
		best    Status
		bestRef arr.Ref
		failed  error
	)
	for _, ref := range refs {
		m.Ref = &ref
		status, err := c.checkManaged(ctx, m)
		if err != nil {
			failed = err
			continue
		}
		if progressRank[status.State] > progressRank[best.State] {
			best, bestRef = status, ref
		}
	}
	// One instance that could not answer may be the one that has it.
	if failed != nil && best.State != Available {
		return Status{}, failed
	}
	m.Ref = &bestRef
	return best, nil
}

func (c Catalog) checkManaged(ctx context.Context, m *Media) (Status, error) {
	details, err := c.Arr.Details(ctx, *m.Ref)
	if err != nil {
		return Status{}, err
	}
	if m.Overview == "" {
		m.Overview = details.Overview
		if m.Overview == "" && details.Card != nil {
			m.Overview = details.Card.Overview
		}
	}
	queue, err := c.Arr.Queue(ctx, true)
	if err != nil {
		return Status{}, err
	}
	if Degraded(queue.Degraded, m.Ref.Service) {
		return Status{}, ErrDegraded
	}
	progress, downloading := arr.Summarize(queue.Items, m.Ref.Service, m.Ref.ID)

	if m.Kind == arr.Movie && details.HasFile {
		return Status{State: Available, Quality: details.Quality, SizeBytes: details.SizeBytes}, nil
	}

	// Season counts and the date added come only from the query form.
	merged, mergedErr := c.Merged(ctx, m)
	if m.Kind == arr.Series && errors.Is(mergedErr, errOtherInstance) {
		seasons, err := c.episodeCounts(ctx, *m.Ref)
		if err != nil {
			return Status{}, err
		}
		merged, mergedErr = arr.Merged{Seasons: seasons}, nil
	}

	if m.Kind == arr.Series {
		var onDisk, aired int
		switch {
		case mergedErr == nil && len(merged.Seasons) > 0:
			for _, s := range merged.Seasons {
				if s.Season > 0 {
					onDisk += s.OnDisk
					aired += s.Aired
				}
			}
		case details.Card != nil && details.Card.Episodes != nil:
			onDisk, aired = details.Card.Episodes.OnDisk, details.Card.Episodes.Aired
		default:
			return Status{}, ErrDegraded
		}
		status := Status{Seasons: merged.Seasons, Progress: progress}
		switch {
		case aired > 0 && onDisk >= aired:
			status.State = Available
		case downloading:
			status.State = Downloading
		case onDisk > 0:
			status.State = Partial
		default:
			status.State = Tracked
		}
		if status.State == Tracked && merged.Acquisition != nil {
			status.Since = merged.Acquisition.AddedAt
		}
		return status, nil
	}

	if downloading {
		return Status{State: Downloading, Progress: progress}, nil
	}
	status := Status{State: Tracked}
	if mergedErr == nil && merged.Acquisition != nil {
		status.Since = merged.Acquisition.AddedAt
	}
	return status, nil
}

// Seasons returns the season counts of a managed series, from the instance
// m.Ref names.
func (c Catalog) Seasons(ctx context.Context, m *Media) ([]arr.Season, error) {
	merged, err := c.Merged(ctx, m)
	if errors.Is(err, errOtherInstance) {
		return c.episodeCounts(ctx, *m.Ref)
	}
	return merged.Seasons, err
}

// episodeCounts counts a series' seasons episode by episode, for when the
// merged record speaks for another instance.
func (c Catalog) episodeCounts(ctx context.Context, ref arr.Ref) ([]arr.Season, error) {
	details, err := c.Arr.Episodes(ctx, ref)
	if err != nil {
		return nil, err
	}
	// Counting part of a series would call it complete too soon.
	if details.Truncated || len(details.Episodes) == 0 {
		return nil, fmt.Errorf("%s did not list every episode of the series", ref.Service)
	}
	byNumber := map[int]*arr.Season{}
	monitored := map[int]bool{}
	for _, e := range details.Episodes {
		monitored[e.Season] = monitored[e.Season] || e.Monitored
	}
	now := time.Now()
	for _, e := range details.Episodes {
		s := byNumber[e.Season]
		if s == nil {
			s = &arr.Season{Season: e.Season, Monitored: monitored[e.Season]}
			byNumber[e.Season] = s
		}
		s.Total++
		// An episode left out of a monitored season is not waited for.
		aired := !e.AirDate.IsZero() && e.AirDate.Before(now) && (e.Monitored || !monitored[e.Season])
		if e.HasFile {
			s.OnDisk++
		}
		if e.HasFile || aired {
			s.Aired++
		}
	}
	out := make([]arr.Season, 0, len(byNumber))
	for _, s := range byNumber {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b arr.Season) int { return a.Season - b.Season })
	return out, nil
}

// Instances lists the title's item in every instance that has it now.
func (c Catalog) Instances(ctx context.Context, m Media) ([]arr.Ref, error) {
	found, err := c.find(ctx, m.Title, m.Year, m.Kind)
	if err != nil {
		return nil, err
	}
	var refs []arr.Ref
	for _, candidate := range found.All {
		if candidate.ExternalID() == m.ExternalID() {
			refs = candidate.managed()
		}
	}
	res, err := c.Arr.Library(ctx, m.Title, m.Kind)
	if err != nil {
		return nil, err
	}
	if Degraded(res.Degraded, m.Service()) {
		return nil, ErrDegraded
	}
	return withHits(refs, m, res.Items), nil
}

// withHits adds to refs the items of the *arrs among the library hits.
func withHits(refs []arr.Ref, m Media, hits []arr.Hit) []arr.Ref {
	for _, hit := range hits {
		ref := arr.Ref{Service: hit.Service, ID: hit.ID}
		if arr.TypeOf(hit.Service) == m.Service() && hit.Kind == m.Kind && hit.IDs.Overlaps(m.IDs) && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// Merged reads the query form and makes sure it is the same title.
func (c Catalog) Merged(ctx context.Context, m *Media) (arr.Merged, error) {
	query := m.Title
	if m.Year > 0 {
		query += " " + strconv.Itoa(m.Year)
	}
	merged, err := c.Arr.DetailsByQuery(ctx, query)
	if err != nil {
		return arr.Merged{}, err
	}
	if merged.Kind != m.Kind || !merged.IDs.Overlaps(m.IDs) {
		return arr.Merged{}, errors.New("the merged record is another title")
	}
	// The merged record speaks for one instance only.
	if m.Ref != nil && merged.Acquisition != nil && merged.Acquisition.Service != m.Ref.Service {
		return arr.Merged{}, errOtherInstance
	}
	return merged, nil
}
