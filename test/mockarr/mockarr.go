// Package mockarr imitates the Radarr, Sonarr, Deluge and Jellyfin endpoints
// that arr-mcp uses, for contract tests against a real arr-mcp.
package mockarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hash is the download id the *arrs report, in upper case. Deluge and history
// report it in lower case.
const Hash = "ABCDEF0123456789ABCDEF0123456789ABCDEF01"

type object = map[string]any

// Stack is the mock services.
type Stack struct {
	Radarr, Sonarr, Deluge, Jellyfin string

	mu     sync.Mutex
	movies []object
	series []object
	posts  []object
}

// Tags maps each label to the id the mock services give it.
var Tags = map[string]int{"movies": 1, "kids-movies": 2, "shows": 3, "kids-shows": 4}

// New starts the mocks on loopback.
func New(t testing.TB) *Stack {
	s := &Stack{}
	for _, m := range []struct {
		url     *string
		handler http.HandlerFunc
	}{
		{&s.Radarr, s.arr("movie")},
		{&s.Sonarr, s.arr("series")},
		{&s.Deluge, s.deluge},
		{&s.Jellyfin, s.jellyfin},
	} {
		srv := httptest.NewServer(m.handler)
		t.Cleanup(srv.Close)
		*m.url = srv.URL
	}
	return s
}

// Posts returns the bodies of the items added.
func (s *Stack) Posts() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.posts)
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func images(poster string) []object {
	return []object{{"coverType": "poster", "remoteUrl": poster}}
}

func (s *Stack) arr(resource string) http.HandlerFunc {
	movie := resource == "movie"
	lookup := object{
		"title": "Alien", "year": 1979, "tmdbId": 348, "imdbId": "tt0078748", "overview": "In space.",
		"runtime": 117, "genres": []string{"Horror"}, "status": "released",
		"images": images("https://image.tmdb.org/t/p/original/abc.jpg"),
	}
	root, taskName := "/movies", "RefreshMovie"
	if !movie {
		lookup = object{
			"title": "Severance", "year": 2022, "tvdbId": 371980, "imdbId": "tt11280740", "overview": "Work.",
			"status": "continuing", "images": images("https://artworks.thetvdb.com/banners/p.jpg"),
			"seasons": []object{{"seasonNumber": 1, "monitored": false}, {"seasonNumber": 2, "monitored": false}},
		}
		root, taskName = "/tv", "RefreshSeries"
	}

	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		list := &s.movies
		if !movie {
			list = &s.series
		}
		var body object
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v3")
		id, idPath := strings.CutPrefix(path, "/"+resource+"/")

		switch {
		case path == "/system/status":
			version := "5.20.0.0"
			if !movie {
				version = "4.0.19.0"
			}
			reply(w, 200, object{"version": version})
		case path == "/qualityprofile":
			reply(w, 200, []object{{"id": 4, "name": "HD-1080p"}})
		case path == "/rootfolder":
			reply(w, 200, []object{{"path": root, "freeSpace": int64(500 << 30)}, {"path": "/kids" + root, "freeSpace": int64(400 << 30)}})
		case path == "/tag":
			tags := []object{}
			for label, n := range Tags {
				tags = append(tags, object{"id": n, "label": label})
			}
			reply(w, 200, tags)
		case path == "/"+resource+"/lookup":
			if len(*list) > 0 {
				reply(w, 200, []object{(*list)[0]})
				return
			}
			reply(w, 200, []object{lookup})
		case path == "/"+resource && r.Method == http.MethodPost:
			s.posts = append(s.posts, body)
			item := object{}
			for k, v := range body {
				item[k] = v
			}
			item["id"], item["hasFile"] = 11, false
			item["added"] = time.Now().UTC().Format(time.RFC3339)
			item["path"] = root + "/X"
			if !movie {
				item["statistics"] = object{"episodeFileCount": 1, "episodeCount": 2, "totalEpisodeCount": 2, "sizeOnDisk": 100, "seasonCount": 2}
				item["seasons"] = []object{
					{"seasonNumber": 1, "monitored": true, "statistics": object{"episodeFileCount": 1, "episodeCount": 2, "totalEpisodeCount": 2}},
					{"seasonNumber": 2, "monitored": false, "statistics": object{"episodeFileCount": 0, "episodeCount": 0, "totalEpisodeCount": 8}},
				}
			}
			*list = append(*list, item)
			reply(w, 201, item)
		case path == "/"+resource:
			reply(w, 200, append([]object{}, *list...))
		case idPath:
			n, err := strconv.Atoi(id)
			if err != nil || n != 11 || len(*list) == 0 {
				reply(w, 404, object{})
				return
			}
			if r.Method == http.MethodPut {
				for k, v := range body {
					(*list)[0][k] = v
				}
			}
			reply(w, 200, (*list)[0])
		case path == "/episode":
			reply(w, 200, []object{
				{"id": 100, "seasonNumber": 1, "episodeNumber": 1, "title": "One", "airDateUtc": "2022-02-18T00:00:00Z", "hasFile": true, "monitored": true, "episodeFileId": 5},
				{"id": 101, "seasonNumber": 1, "episodeNumber": 2, "title": "Two", "airDateUtc": "2022-02-18T00:00:00Z", "hasFile": false, "monitored": true},
			})
		case path == "/episodefile":
			reply(w, 200, []object{{"id": 5, "seasonNumber": 1, "size": 100}})
		case path == "/command" && r.Method == http.MethodPost:
			reply(w, 201, object{"id": 77, "name": body["name"], "status": "queued"})
		case path == "/command":
			reply(w, 200, []object{})
		case path == "/queue":
			records := []object{}
			if len(*list) > 0 {
				idField, rows := "movieId", []int{1}
				if !movie {
					idField, rows = "seriesId", []int{2, 3}
				}
				for _, n := range rows {
					records = append(records, object{
						"id": n, idField: 11, "title": "Release", "status": "downloading", "trackedDownloadState": "importPending",
						"protocol": "torrent", "size": 1000, "sizeleft": 250, "timeleft": "00:04:32", "downloadId": Hash,
						"statusMessages": []object{{"title": "Release", "messages": []string{"No files found"}}},
					})
				}
			}
			reply(w, 200, object{"page": 1, "pageSize": 200, "totalRecords": len(records), "records": records})
		case path == "/history":
			idField := "movieId"
			if !movie {
				idField = "seriesId"
			}
			now := time.Now().UTC()
			records := []object{
				{"id": 9, idField: 11, "eventType": "downloadFolderImported", "date": now.Format(time.RFC3339), "sourceTitle": "Release", "downloadId": Hash, "quality": object{"quality": object{"name": "Bluray-1080p"}}, "data": object{}},
				{"id": 8, idField: 11, "eventType": "grabbed", "date": now.Add(-time.Hour).Format(time.RFC3339), "sourceTitle": "Release", "downloadId": Hash, "data": object{}},
			}
			reply(w, 200, object{"page": 1, "pageSize": 200, "totalRecords": len(records), "records": records})
		case path == "/calendar":
			tomorrow := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
			if movie {
				reply(w, 200, []object{{"id": 11, "title": "Alien", "digitalRelease": tomorrow, "hasFile": false, "monitored": true}})
				return
			}
			reply(w, 200, []object{{"id": 100, "title": "Ep", "seasonNumber": 2, "episodeNumber": 1, "airDateUtc": tomorrow, "hasFile": false, "monitored": true, "series": object{"title": "Severance"}}})
		case path == "/diskspace":
			reply(w, 200, []object{{"path": "/", "label": "", "freeSpace": int64(500 << 30), "totalSpace": int64(1000 << 30)}})
		case path == "/health":
			reply(w, 200, []object{})
		case path == "/system/task":
			reply(w, 200, []object{{"taskName": taskName, "lastExecution": time.Now().UTC().Format(time.RFC3339)}})
		default:
			reply(w, 404, object{})
		}
	}
}

func (s *Stack) deluge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	var result, rpcError any
	switch req.Method {
	case "auth.login", "web.connected":
		result = true
	case "core.get_torrents_status":
		result = object{strings.ToLower(Hash): object{
			"name": "Release", "state": "Downloading", "paused": false, "is_finished": false,
			"total_size": 1000, "total_remaining": 200, "eta": 120, "label": "kids-movies",
			"download_location": "/dl", "trackers": []any{}, "ratio": 0,
		}}
	case "core.get_config_values":
		result = object{"enabled_plugins": []string{"Label"}, "download_location": "/dl"}
	case "core.is_session_paused":
		result = false
	case "daemon.get_version":
		result = "2.1.1"
	default:
		rpcError = object{"code": 2, "message": "Unknown method"}
	}
	http.SetCookie(w, &http.Cookie{Name: "_session_id", Value: "abc", Path: "/json", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode}) // #nosec G124 -- test double over loopback
	reply(w, 200, object{"id": req.ID, "result": result, "error": rpcError})
}

func (s *Stack) jellyfin(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/System/Info":
		reply(w, 200, object{"Version": "10.11.0"})
	case "/Users":
		reply(w, 200, []object{{"Id": "u1", "Name": "viewer"}})
	case "/ScheduledTasks":
		reply(w, 200, []object{})
	case "/Items":
		query := strings.ToLower(r.URL.Query().Get("searchTerm"))
		kinds := r.URL.Query().Get("includeItemTypes")
		items := []object{}
		if strings.Contains(kinds, "Movie") || kinds == "" {
			if query == "" || strings.Contains("heat", query) {
				items = append(items, object{"Id": "j1", "Name": "Heat", "Type": "Movie", "ProductionYear": 1995, "ProviderIds": object{"Tmdb": "949"}, "UserData": object{"Played": false}})
			}
		}
		reply(w, 200, object{"Items": items, "TotalRecordCount": len(items)})
	default:
		reply(w, 404, object{})
	}
}
