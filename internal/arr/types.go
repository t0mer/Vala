package arr

import "time"

// The services and kinds Vala uses.
const (
	Radarr = "radarr"
	Sonarr = "sonarr"
	Deluge = "deluge"

	Movie  = "movie"
	Series = "series"
)

// IDs are a title's ids in outside databases.
type IDs struct {
	TMDB int    `json:"tmdb,omitempty"`
	TVDB int    `json:"tvdb,omitempty"`
	IMDB string `json:"imdb,omitempty"`
}

// Overlaps reports whether the two share any id.
func (a IDs) Overlaps(b IDs) bool {
	return (a.TMDB != 0 && a.TMDB == b.TMDB) ||
		(a.TVDB != 0 && a.TVDB == b.TVDB) ||
		(a.IMDB != "" && a.IMDB == b.IMDB)
}

// Ref names an item inside Radarr or Sonarr.
type Ref struct {
	Service string `json:"service"`
	ID      string `json:"id"`
}

// Hit is one search result.
type Hit struct {
	Service   string             `json:"service"`
	Source    string             `json:"source"`
	Kind      string             `json:"kind"`
	ID        string             `json:"id"`
	Title     string             `json:"title"`
	Year      int                `json:"year"`
	IDs       IDs                `json:"ids"`
	Ratings   map[string]float64 `json:"ratings"`
	HasFile   bool               `json:"hasFile"`
	SizeBytes int64              `json:"sizeBytes"`
}

// Episodes counts a series' episodes on disk against those aired.
type Episodes struct {
	OnDisk int `json:"onDisk"`
	Aired  int `json:"aired"`
}

// Card is the poster card arr-mcp sends beside a result.
type Card struct {
	Type           string    `json:"type"`
	Title          string    `json:"title"`
	Year           int       `json:"year"`
	IDs            IDs       `json:"ids"`
	Poster         string    `json:"poster"`
	Overview       string    `json:"overview"`
	Genres         []string  `json:"genres"`
	RuntimeMinutes int       `json:"runtimeMinutes"`
	SeasonCount    int       `json:"seasonCount"`
	Episodes       *Episodes `json:"episodes"`
	Links          struct {
		TMDB string `json:"tmdb"`
		IMDB string `json:"imdb"`
	} `json:"links"`
	Ref *Ref `json:"ref"`
}

// Search is the answer of search_media.
type Search struct {
	Items    []Hit    `json:"items"`
	Degraded []string `json:"degraded"`
	Cards    []Card   `json:"-"`
}

// Details is one managed item, asked for by service and id.
type Details struct {
	Service   string             `json:"service"`
	Kind      string             `json:"kind"`
	ID        string             `json:"id"`
	Title     string             `json:"title"`
	Year      int                `json:"year"`
	Overview  string             `json:"overview"`
	Monitored bool               `json:"monitored"`
	HasFile   bool               `json:"hasFile"`
	SizeBytes int64              `json:"sizeBytes"`
	Quality   string             `json:"quality"`
	Tags      []string           `json:"tags"`
	IDs       IDs                `json:"ids"`
	Ratings   map[string]float64 `json:"ratings"`
	Card      *Card              `json:"-"`
	// Episodes come only when asked for in full.
	Episodes  []Episode `json:"episodes"`
	Truncated bool      `json:"episodesTruncated"`
}

// Episode is one episode of a series.
type Episode struct {
	Season    int       `json:"season"`
	HasFile   bool      `json:"hasFile"`
	Monitored bool      `json:"monitored"`
	AirDate   time.Time `json:"airDate"`
}

// Season is one season's counts.
type Season struct {
	Season    int  `json:"season"`
	Monitored bool `json:"monitored"`
	OnDisk    int  `json:"onDisk"`
	Aired     int  `json:"aired"`
	Total     int  `json:"total"`
}

// Acquisition is what the *arr knows about a title.
type Acquisition struct {
	Service        string    `json:"service"`
	ID             string    `json:"id"`
	Monitored      bool      `json:"monitored"`
	HasFile        bool      `json:"hasFile"`
	QualityProfile string    `json:"qualityProfile"`
	Path           string    `json:"path"`
	Quality        string    `json:"quality"`
	SizeBytes      int64     `json:"sizeBytes"`
	AddedAt        time.Time `json:"addedAt"`
}

// Merged is the record asked for by query, with season counts.
type Merged struct {
	Kind        string       `json:"kind"`
	Title       string       `json:"title"`
	Year        int          `json:"year"`
	IDs         IDs          `json:"ids"`
	Acquisition *Acquisition `json:"acquisition"`
	Seasons     []Season     `json:"seasons"`
}

// QueueItem is one download. A season pack is one row per episode, all with the
// same DownloadID.
type QueueItem struct {
	Service        string   `json:"service"`
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Status         string   `json:"status"`
	SizeBytes      int64    `json:"sizeBytes"`
	RemainingBytes int64    `json:"remainingBytes"`
	ETASeconds     *int64   `json:"etaSeconds"`
	MediaID        string   `json:"mediaId"`
	ImportState    string   `json:"importState"`
	DownloadID     string   `json:"downloadId"`
	StatusMessages []string `json:"statusMessages"`
	ErrorMessage   string   `json:"errorMessage"`
	Category       string   `json:"category"`
}

// Queue is the answer of get_queue.
type Queue struct {
	Items    []QueueItem `json:"items"`
	Degraded []string    `json:"degraded"`
}

// The history events Vala acts on.
const (
	EventGrabbed  = "grabbed"
	EventImported = "imported"
	EventFailed   = "failed"
)

// HistoryEntry is one event of an item.
type HistoryEntry struct {
	Service    string    `json:"service"`
	At         time.Time `json:"at"`
	Event      string    `json:"event"`
	Title      string    `json:"title"`
	MediaID    string    `json:"mediaId"`
	EpisodeID  string    `json:"episodeId"`
	DownloadID string    `json:"downloadId"`
	Quality    string    `json:"quality"`
}

// History is the answer of get_history.
type History struct {
	Items    []HistoryEntry `json:"items"`
	Degraded []string       `json:"degraded"`
}

// RootFolder is a library folder of an *arr.
type RootFolder struct {
	Path      string `json:"path"`
	FreeBytes *int64 `json:"freeSpaceBytes"`
}

// Profile is a quality profile.
type Profile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Instance holds what one *arr offers when adding.
type Instance struct {
	Instance        string       `json:"instance"`
	QualityProfiles []Profile    `json:"qualityProfiles"`
	RootFolders     []RootFolder `json:"rootFolders"`
	Tags            []string     `json:"tags"`
}

// Options is the answer of get_instance_options.
type Options struct {
	Items    []Instance `json:"items"`
	Degraded []string   `json:"degraded"`
}

// CalendarItem is an upcoming film or episode.
type CalendarItem struct {
	Service     string    `json:"service"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	SeriesTitle string    `json:"seriesTitle"`
	Season      int       `json:"season"`
	Episode     int       `json:"episode"`
	Date        time.Time `json:"date"`
	HasFile     bool      `json:"hasFile"`
}

// Calendar is the answer of get_calendar.
type Calendar struct {
	Items    []CalendarItem `json:"items"`
	Degraded []string       `json:"degraded"`
}

// Health is the answer of get_stack_health.
type Health struct {
	Services []struct {
		OK      bool   `json:"ok"`
		Service string `json:"service"`
		Version string `json:"version"`
		Error   *struct {
			Kind   string `json:"kind"`
			Detail string `json:"detail"`
		} `json:"error"`
	} `json:"services"`
	Disks struct {
		Items []struct {
			FreeSpace  int64    `json:"freeSpace"`
			TotalSpace int64    `json:"totalSpace"`
			Services   []string `json:"services"`
			Mounts     []string `json:"mounts"`
		} `json:"items"`
	} `json:"disks"`
	Degraded []string `json:"degraded"`
}

// Diagnosis is the answer of diagnose_media.
type Diagnosis struct {
	Verdict struct {
		Stage   string `json:"stage"`
		Summary string `json:"summary"`
		Remedy  string `json:"remedy"`
	} `json:"verdict"`
	Degraded []string `json:"degraded"`
}

// WriteResult is the answer of a write tool.
type WriteResult struct {
	Applied    bool   `json:"applied"`
	NoOp       bool   `json:"noop"`
	Summary    string `json:"summary"`
	Permission struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason"`
		Remedy  string `json:"remedy"`
	} `json:"permission"`
	ConfirmToken string   `json:"confirm_token"`
	ConfirmError string   `json:"confirm_error"`
	Warnings     []string `json:"warnings"`
	Result       struct {
		ID int `json:"id"`
	} `json:"result"`
}
