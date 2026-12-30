// Package fakearr is an in-memory arr-mcp for tests. It follows the behaviour
// observed in arr-mcp 2.12.0: fenced text, poster cards in _meta, writes that
// take a preview and a confirmation, and refusals as results with IsError.
package fakearr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/t0mer/vala/internal/arr"
)

// Token is the bearer token the fake accepts.
const Token = "fake-arr-token" // #nosec G101 -- not a credential

// Title is a film or series known to the metadata databases.
type Title struct {
	Kind     string
	Title    string
	Year     int
	IDs      arr.IDs
	Poster   string
	Overview string
	Genres   []string
	Runtime  int
}

// Item is a title managed by an *arr.
type Item struct {
	Title
	// Instance is the id of the instance holding the item, when there are
	// several of its service.
	Instance  string
	ID        int
	HasFile   bool
	Monitored bool
	Tags      []string
	Quality   string
	SizeBytes int64
	Profile   string
	Root      string
	Seasons   []arr.Season
	AddedAt   time.Time
}

// Service returns the *arr that manages the item.
func (i *Item) Service() string {
	if i.Instance != "" {
		return i.Instance
	}
	return serviceFor(i.Kind)
}

func serviceFor(kind string) string {
	if kind == arr.Series {
		return arr.Sonarr
	}
	return arr.Radarr
}

// Call is one tool call.
type Call struct {
	Tool string
	Args map[string]any
}

// Server is the fake. Change its state only through Lock or before use.
type Server struct {
	URL string

	mu sync.Mutex
	// Catalog is what a discover search can find.
	Catalog []Title
	// Items are managed by Radarr and Sonarr.
	Items []*Item
	// MediaServer is what only the media server has.
	MediaServer []Title
	Queue       []arr.QueueItem
	History     []arr.HistoryEntry
	Calendar    []arr.CalendarItem
	Options     map[string]arr.Instance
	Degraded    []string
	// ReadOnly refuses every write, as a read-only token does.
	ReadOnly bool
	// Down makes every request fail.
	Down bool
	// LoseAnswer carries out the confirmed call of this tool and then fails
	// the request, as when the connection drops.
	LoseAnswer string
	// FailTool makes the named tool return this error.
	FailTool map[string]string

	calls  []Call
	nextID int
	tokens map[string]string
}

// New starts a fake with one instance each of Radarr and Sonarr.
func New(t testing.TB) *Server {
	s := &Server{nextID: 10, tokens: map[string]string{}, FailTool: map[string]string{}}
	free := int64(500 << 30)
	s.Options = map[string]arr.Instance{}
	for service, path := range map[string]string{arr.Radarr: "/movies", arr.Sonarr: "/tv"} {
		s.Options[service] = arr.Instance{
			Instance:        service,
			QualityProfiles: []arr.Profile{{ID: 4, Name: "HD-1080p"}},
			RootFolders:     []arr.RootFolder{{Path: path, FreeBytes: &free}},
			Tags:            []string{"movies", "kids-movies", "shows", "kids-shows"},
		}
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "fake-arr-mcp", Version: "2.12.0"}, nil)
	for name, handler := range map[string]func(map[string]any) (any, []arr.Card, error){
		"search_media":         s.searchMedia,
		"get_media_details":    s.mediaDetails,
		"get_queue":            s.getQueue,
		"get_history":          s.getHistory,
		"get_instance_options": s.instanceOptions,
		"get_calendar":         s.getCalendar,
		"get_stack_health":     s.stackHealth,
		"diagnose_media":       s.diagnose,
		"add_media":            s.addMedia,
		"set_monitoring":       s.setMonitoring,
		"trigger_search":       s.triggerSearch,
	} {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := map[string]any{}
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
					return nil, err
				}
				return s.run(name, args, handler), nil
			})
	}
	inner := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.mu.Lock()
		down, lose := s.Down, s.LoseAnswer
		s.mu.Unlock()
		if lose != "" && bytes.Contains(body, []byte(`"`+lose+`"`)) && bytes.Contains(body, []byte(`"confirm"`)) {
			inner.ServeHTTP(httptest.NewRecorder(), r)
			http.Error(w, "connection lost", http.StatusBadGateway)
			return
		}
		switch {
		case down:
			http.Error(w, "down", http.StatusBadGateway)
		case r.Header.Get("Authorization") != "Bearer "+Token:
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		default:
			inner.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	s.URL = ts.URL + "/mcp"
	return s
}

// Split gives a service several instances, each a copy of the single one.
func (s *Server) Split(service string, names ...string) {
	s.Lock(func() {
		only := s.Options[service]
		delete(s.Options, service)
		for _, name := range names {
			o := only
			o.Instance = service + "/" + name
			o.Tags = nil
			s.Options[o.Instance] = o
		}
	})
}

// instances lists the ids of a service.
func (s *Server) instances(service string) []string {
	var out []string
	for id := range s.Options {
		if arr.TypeOf(id) == service {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// named joins the service and instance arguments, as arr-mcp takes them.
func named(args map[string]any) string {
	if instance := str(args, "instance"); instance != "" {
		return str(args, "service") + "/" + instance
	}
	return str(args, "service")
}

// Lock runs f while no tool call is in progress.
func (s *Server) Lock(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// Calls returns the calls made to the given tools, or all of them.
func (s *Server) Calls(tools ...string) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if len(tools) == 0 || slices.Contains(tools, c.Tool) {
			out = append(out, c)
		}
	}
	return out
}

// Applied returns the confirmed writes of a tool.
func (s *Server) Applied(tool string) []Call {
	var out []Call
	for _, c := range s.Calls(tool) {
		if str(c.Args, "confirm") != "" {
			out = append(out, c)
		}
	}
	return out
}

// held returns the item an instance has, or nil.
func (s *Server) held(service, kind string, externalID int) *Item {
	for _, i := range s.Items {
		if i.Service() == service && i.Kind == kind && externalOf(kind, i.IDs) == externalID {
			return i
		}
	}
	return nil
}

// Item returns the managed item of a kind with the given external id.
func (s *Server) Item(kind string, externalID int) *Item {
	for _, i := range s.Items {
		if i.Kind == kind && externalOf(kind, i.IDs) == externalID {
			return i
		}
	}
	return nil
}

func (s *Server) run(tool string, args map[string]any, handler func(map[string]any) (any, []arr.Card, error)) *mcp.CallToolResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Call{Tool: tool, Args: args})

	var out any
	var cards []arr.Card
	var err error
	if msg := s.FailTool[tool]; msg != "" {
		err = fmt.Errorf("%s", msg)
	} else {
		out, cards, err = handler(args)
	}
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
	}
	res := &mcp.CallToolResult{
		StructuredContent: fenceAll(out),
		Content:           []mcp.Content{&mcp.TextContent{Text: "ok"}},
	}
	if len(cards) > 0 {
		res.Meta = mcp.Meta{"arr-mcp/cards": map[string]any{
			"view": "grid", "total": len(cards), "items": fenceAll(cards),
		}}
	}
	return res
}

// The fields arr-mcp treats as outside text.
var fencedFields = map[string]bool{
	"title": true, "seriesTitle": true, "overview": true, "name": true, "path": true,
	"genres": true, "tags": true, "quality": true, "qualityProfile": true, "statusMessages": true,
}

func fence(s string) string {
	s = strings.NewReplacer("<", `\u003c`, ">", `\u003e`).Replace(s)
	return "<<untrusted:radarr.title>>" + s + "<</>>"
}

func fenceAll(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var generic any
	if err := json.Unmarshal(data, &generic); err != nil {
		panic(err)
	}
	var walk func(v any, fenced bool) any
	walk = func(v any, fenced bool) any {
		switch t := v.(type) {
		case string:
			if fenced {
				return fence(t)
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i], fenced)
			}
		case map[string]any:
			for k := range t {
				t[k] = walk(t[k], fencedFields[k])
			}
		}
		return v
	}
	return walk(generic, false)
}

func str(args map[string]any, name string) string {
	v, _ := args[name].(string)
	return v
}

func number(args map[string]any, name string) (int, bool) {
	v, ok := args[name].(float64)
	return int(v), ok
}

func externalOf(kind string, ids arr.IDs) int {
	if kind == arr.Series {
		return ids.TVDB
	}
	return ids.TMDB
}

func (s *Server) degraded() []string {
	return append([]string{}, s.Degraded...)
}

func (s *Server) isDegraded(service string) bool {
	return slices.Contains(s.Degraded, service)
}

var trailingYear = func(q string) (string, int) {
	i := strings.LastIndexByte(q, ' ')
	if i < 0 {
		return q, 0
	}
	if y, err := strconv.Atoi(q[i+1:]); err == nil && y > 1880 && y < 2200 {
		return q[:i], y
	}
	return q, 0
}

func matches(title Title, query string) bool {
	name, _ := trailingYear(query)
	return strings.Contains(strings.ToLower(title.Title), strings.ToLower(name))
}

func (s *Server) card(t Title, item *Item) arr.Card {
	c := arr.Card{
		Type: t.Kind, Title: t.Title, Year: t.Year, IDs: t.IDs, Poster: t.Poster,
		Genres: t.Genres, RuntimeMinutes: t.Runtime,
	}
	if t.IDs.IMDB != "" {
		c.Links.IMDB = "https://www.imdb.com/title/" + t.IDs.IMDB + "/"
	}
	if item != nil {
		c.Ref = &arr.Ref{Service: item.Service(), ID: strconv.Itoa(item.ID)}
		if item.Kind == arr.Series {
			e := arr.Episodes{}
			for _, season := range item.Seasons {
				e.OnDisk += season.OnDisk
				e.Aired += season.Aired
			}
			c.Episodes, c.SeasonCount = &e, len(item.Seasons)
		}
	}
	return c
}

func (s *Server) searchMedia(args map[string]any) (any, []arr.Card, error) {
	query, source, kind := str(args, "query"), str(args, "source"), str(args, "kind")
	hits := []arr.Hit{}
	var cards []arr.Card
	add := func(t Title, item *Item, service string) {
		h := arr.Hit{Service: service, Source: source, Kind: t.Kind, Title: t.Title, Year: t.Year, IDs: t.IDs,
			Ratings: map[string]float64{"tmdb": 7.9}}
		h.ID = strconv.Itoa(externalOf(t.Kind, t.IDs))
		if item != nil {
			h.ID, h.HasFile = strconv.Itoa(item.ID), item.HasFile
		}
		card := s.card(t, item)
		if service == "jellyfin" {
			h.Kind = "item"
		}
		hits = append(hits, h)
		cards = append(cards, card)
	}
	wanted := func(t Title) bool {
		return (kind == "" || t.Kind == kind) && matches(t, query)
	}
	if source == "discover" {
		for _, t := range s.Catalog {
			for _, service := range s.instances(serviceFor(t.Kind)) {
				if wanted(t) && !s.isDegraded(service) {
					add(t, s.held(service, t.Kind, externalOf(t.Kind, t.IDs)), service)
				}
			}
		}
	} else {
		for _, item := range s.Items {
			if wanted(item.Title) && !s.isDegraded(item.Service()) {
				add(item.Title, item, item.Service())
			}
		}
		for _, t := range s.MediaServer {
			if wanted(t) && !s.isDegraded("jellyfin") {
				add(t, nil, "jellyfin")
			}
		}
	}
	return map[string]any{"items": hits, "degraded": s.degraded()}, cards, nil
}

func (s *Server) byID(service, id string) (*Item, error) {
	for _, item := range s.Items {
		if item.Service() == service && strconv.Itoa(item.ID) == id {
			return item, nil
		}
	}
	return nil, fmt.Errorf("%s was not found: HTTP 404. This id does not exist", service)
}

// episodes spells out the season counts.
func episodes(seasons []arr.Season) []arr.Episode {
	out := []arr.Episode{}
	for _, x := range seasons {
		for i := range max(x.Total, x.Aired, x.OnDisk) {
			e := arr.Episode{Season: x.Season, Monitored: x.Monitored, HasFile: i < x.OnDisk, AirDate: time.Now().AddDate(0, 1, 0)}
			if i < x.Aired {
				e.AirDate = time.Now().AddDate(0, -1, 0)
			}
			out = append(out, e)
		}
	}
	return out
}

func (s *Server) mediaDetails(args map[string]any) (any, []arr.Card, error) {
	if service := named(args); service != "" {
		item, err := s.byID(service, str(args, "id"))
		if err != nil {
			return nil, nil, err
		}
		card := s.card(item.Title, item)
		card.Overview = item.Overview
		out := map[string]any{
			"service": service, "kind": item.Kind, "id": strconv.Itoa(item.ID), "title": item.Title.Title,
			"year": item.Year, "overview": item.Overview, "monitored": item.Monitored, "ids": item.IDs,
			"tags": item.Tags, "sizeBytes": item.SizeBytes,
		}
		if item.Kind == arr.Movie {
			out["hasFile"] = item.HasFile
			if item.HasFile {
				out["quality"] = item.Quality
			}
		} else {
			seasons := []map[string]any{}
			for _, x := range item.Seasons {
				seasons = append(seasons, map[string]any{"season": x.Season, "monitored": x.Monitored})
			}
			out["seasons"] = seasons
			if str(args, "detail") == "full" {
				out["episodes"] = episodes(item.Seasons)
			}
		}
		return out, []arr.Card{card}, nil
	}

	query := str(args, "query")
	for _, item := range s.Items {
		if !matches(item.Title, query) {
			continue
		}
		if _, year := trailingYear(query); year != 0 && year != item.Year {
			continue
		}
		return map[string]any{
			"kind": item.Kind, "title": item.Title.Title, "year": item.Year, "ids": item.IDs,
			"acquisition": arr.Acquisition{Service: item.Service(), ID: strconv.Itoa(item.ID), Monitored: item.Monitored,
				HasFile: item.HasFile, QualityProfile: item.Profile, Path: item.Root + "/" + item.Title.Title,
				Quality: item.Quality, SizeBytes: item.SizeBytes, AddedAt: item.AddedAt},
			"seasons": item.Seasons, "presence": "arr_only",
		}, nil, nil
	}
	return nil, nil, fmt.Errorf("Nothing in your library matches %q", query) //nolint:staticcheck // the words arr-mcp uses
}

func (s *Server) getQueue(args map[string]any) (any, []arr.Card, error) {
	full := str(args, "detail") == "full"
	rows := []arr.QueueItem{}
	for _, row := range s.Queue {
		if s.isDegraded(row.Service) {
			continue
		}
		if row.Service == arr.Deluge && !full {
			continue
		}
		rows = append(rows, row)
	}
	return map[string]any{"items": rows, "total": len(rows), "degraded": s.degraded()}, nil, nil
}

func (s *Server) getHistory(args map[string]any) (any, []arr.Card, error) {
	service, id, since := named(args), str(args, "id"), str(args, "since")
	rows := []arr.HistoryEntry{}
	for _, row := range s.History {
		if row.Service != service || row.MediaID != id || s.isDegraded(service) {
			continue
		}
		if since != "" && row.At.UTC().Format(time.DateOnly) < since {
			continue
		}
		row.DownloadID = strings.ToLower(row.DownloadID)
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b arr.HistoryEntry) int { return b.At.Compare(a.At) })
	return map[string]any{"items": rows, "degraded": s.degraded()}, nil, nil
}

func (s *Server) instanceOptions(args map[string]any) (any, []arr.Card, error) {
	service := str(args, "service")
	items := []arr.Instance{}
	for _, id := range s.instances(service) {
		if !s.isDegraded(id) {
			items = append(items, s.Options[id])
		}
	}
	return map[string]any{"items": items, "degraded": s.degraded()}, nil, nil
}

func (s *Server) getCalendar(map[string]any) (any, []arr.Card, error) {
	return map[string]any{"items": append([]arr.CalendarItem{}, s.Calendar...), "degraded": s.degraded()}, nil, nil
}

func (s *Server) stackHealth(map[string]any) (any, []arr.Card, error) {
	services := []map[string]any{}
	for _, name := range []string{arr.Radarr, arr.Sonarr, arr.Deluge} {
		entry := map[string]any{"service": name, "ok": !s.isDegraded(name), "version": "5.0"}
		if s.isDegraded(name) {
			entry["error"] = map[string]any{"kind": "unreachable", "detail": "connection refused"}
		}
		services = append(services, entry)
	}
	return map[string]any{
		"services": services,
		"disks":    map[string]any{"items": []any{map[string]any{"freeSpace": int64(500 << 30), "totalSpace": int64(1000 << 30), "mounts": []string{"/"}}}},
		"degraded": s.degraded(),
	}, nil, nil
}

func (s *Server) diagnose(args map[string]any) (any, []arr.Card, error) {
	return map[string]any{"verdict": map[string]any{"stage": "queue", "summary": "The download cannot be imported."}, "degraded": s.degraded()}, nil, nil
}

// write follows arr-mcp's protocol: refusal, no-op, preview, then confirm.
func (s *Server) write(tool string, args map[string]any, noop bool, apply func() map[string]any) (any, []arr.Card, error) {
	service := named(args)
	if s.ReadOnly {
		return nil, nil, fmt.Errorf("%s permission denied: token 'vala' is read-only", tool)
	}
	base := map[string]any{"tool": tool, "service": service, "applied": false, "noop": noop,
		"summary": tool + " on " + service, "permission": map[string]any{"allowed": true}}
	if noop {
		return base, nil, nil
	}
	plain := map[string]any{}
	for k, v := range args {
		if k != "confirm" {
			plain[k] = v
		}
	}
	key, err := json.Marshal([]any{tool, plain})
	if err != nil {
		return nil, nil, err
	}
	token := str(args, "confirm")
	if want, ok := s.tokens[token]; token == "" || !ok || want != string(key) {
		s.nextID++
		fresh := "v2.token." + strconv.Itoa(s.nextID)
		s.tokens[fresh] = string(key)
		base["confirm_token"] = fresh
		if token != "" {
			base["confirm_error"] = "the confirmation token is not valid"
		}
		return base, nil, nil
	}
	delete(s.tokens, token)
	base["applied"] = true
	base["result"] = apply()
	return base, nil, nil
}

func (s *Server) addMedia(args map[string]any) (any, []arr.Card, error) {
	service := named(args)
	kind := arr.Movie
	if arr.TypeOf(service) == arr.Sonarr {
		kind = arr.Series
	}
	external, err := strconv.Atoi(str(args, "external_id"))
	if err != nil {
		return nil, nil, fmt.Errorf("Input validation error: external_id must be a string") //nolint:staticcheck // the words arr-mcp uses
	}
	if s.isDegraded(service) {
		return nil, nil, fmt.Errorf("%s is unreachable", service)
	}
	existing := s.held(service, kind, external)
	if existing != nil {
		return s.write("add_media", args, true, nil)
	}
	options := s.Options[service]
	var tags []string
	if raw, ok := args["tags"].([]any); ok {
		for _, t := range raw {
			tag, _ := t.(string)
			if !slices.Contains(options.Tags, tag) {
				return nil, nil, fmt.Errorf("unknown tag %q", tag)
			}
			tags = append(tags, tag)
		}
	}
	profile, root := str(args, "quality_profile"), str(args, "root_folder")
	if profile == "" && len(options.QualityProfiles) > 1 {
		return nil, nil, fmt.Errorf("name a quality profile")
	}
	if root == "" && len(options.RootFolders) > 1 {
		return nil, nil, fmt.Errorf("name a root folder")
	}
	var title *Title
	for i := range s.Catalog {
		if s.Catalog[i].Kind == kind && externalOf(kind, s.Catalog[i].IDs) == external {
			title = &s.Catalog[i]
		}
	}
	if title == nil {
		return nil, nil, fmt.Errorf("no title with that id")
	}
	return s.write("add_media", args, false, func() map[string]any {
		s.nextID++
		item := &Item{Title: *title, Instance: service, ID: s.nextID, Monitored: true, Tags: tags, Profile: profile, Root: root, AddedAt: time.Now()}
		s.Items = append(s.Items, item)
		return map[string]any{"id": item.ID, "title": item.Title.Title}
	})
}

func (s *Server) setMonitoring(args map[string]any) (any, []arr.Card, error) {
	item, err := s.byID(named(args), str(args, "id"))
	if err != nil {
		return nil, nil, err
	}
	season, ok := number(args, "season")
	if !ok {
		return nil, nil, fmt.Errorf("name a season")
	}
	for i := range item.Seasons {
		if item.Seasons[i].Season == season {
			// The season form is never a no-op and does not search.
			return s.write("set_monitoring", args, false, func() map[string]any {
				item.Seasons[i].Monitored = true
				return map[string]any{"monitored": true}
			})
		}
	}
	return nil, nil, fmt.Errorf("the series has no season %d", season)
}

func (s *Server) triggerSearch(args map[string]any) (any, []arr.Card, error) {
	if _, err := s.byID(named(args), str(args, "id")); err != nil {
		return nil, nil, err
	}
	return s.write("trigger_search", args, false, func() map[string]any {
		return map[string]any{"name": "Search", "status": "queued"}
	})
}
