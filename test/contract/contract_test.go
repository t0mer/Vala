//go:build contract

// Package contract runs Vala's client against a real arr-mcp container that
// talks to mock *arr services. It needs Docker and Linux host networking:
//
//	go test -tags contract ./test/contract/
package contract

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/test/mockarr"
)

const (
	image = "ghcr.io/bardesss/arr-mcp:2.12.0"
	token = "contract-test-token-0123456789abcdef"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startArrMCP(t *testing.T, stack *mockarr.Stack) string {
	dir := t.TempDir()
	config := fmt.Sprintf(`auth:
  tokens:
    - { name: vala, tier: write, token: %q }
services:
  radarr:   { url: %q, api_key: k, permissions: { safe_write: true } }
  sonarr:   { url: %q, api_key: k, permissions: { safe_write: true } }
  deluge:   { url: %q, password: deluge }
  jellyfin: { url: %q, api_key: k, default_user: viewer }
`, token, stack.Radarr, stack.Sonarr, stack.Deluge, stack.Jellyfin)
	// arr-mcp rewrites the file and runs as another user.
	if err := os.Chmod(dir, 0o777); err != nil { // #nosec G302
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(config), 0o666); err != nil { // #nosec G306
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "config.yaml"), 0o666); err != nil { // #nosec G302
		t.Fatal(err)
	}

	port := freePort(t)
	name := fmt.Sprintf("vala-contract-%d", port)
	out, err := exec.Command("docker", "run", "-d", "--name", name, "--network", "host", // #nosec G204
		"-e", fmt.Sprintf("ARR_MCP_PORT=%d", port),
		"-e", fmt.Sprintf("PUID=%d", os.Getuid()), "-e", fmt.Sprintf("PGID=%d", os.Getgid()),
		"-v", dir+":/config", image).CombinedOutput()
	if err != nil {
		t.Fatalf("starting arr-mcp: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "50", name).CombinedOutput() // #nosec G204
			t.Logf("arr-mcp log:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", name).Run() // #nosec G204
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := http.Get(base + "/healthz") // #nosec G107
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base + "/mcp"
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("arr-mcp did not become healthy")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestContract(t *testing.T) {
	ctx := context.Background()
	stack := mockarr.New(t)
	client := arr.New(startArrMCP(t, stack), token)
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	found, err := client.Discover(ctx, "Alien 1979", arr.Movie)
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Items) == 0 || found.Items[0].IDs.TMDB != 348 || found.Items[0].Title != "Alien" {
		t.Fatalf("discover: %+v degraded=%v", found.Items, found.Degraded)
	}
	if len(found.Cards) == 0 || !strings.HasPrefix(found.Cards[0].Poster, "https://image.tmdb.org/") {
		t.Fatalf("posters are missing: %+v", found.Cards)
	}
	if found.Cards[0].Ref != nil {
		t.Fatalf("an unmanaged title has no ref: %+v", found.Cards[0].Ref)
	}

	options, err := client.Options(ctx, arr.Radarr)
	if err != nil || len(options.Items) != 1 || len(options.Items[0].RootFolders) != 2 {
		t.Fatalf("options: %+v, %v", options, err)
	}
	if o := options.Items[0]; o.RootFolders[0].Path != "/movies" || o.QualityProfiles[0].Name != "HD-1080p" || o.RootFolders[0].FreeBytes == nil {
		t.Fatalf("options are not unfenced: %+v", o)
	}

	add := arr.Add{Service: arr.Radarr, ExternalID: 348, Tag: "kids-movies", QualityProfile: "HD-1080p", RootFolder: "/kids/movies"}
	var toolErr *arr.ToolError
	bad := add
	bad.Tag = "no-such-label"
	if _, err := client.AddMedia(ctx, bad); !errors.As(err, &toolErr) {
		t.Fatalf("an unknown tag must be refused: %v", err)
	}
	if len(stack.Posts()) != 0 {
		t.Fatal("a refused add reached Radarr")
	}

	added, err := client.AddMedia(ctx, add)
	if err != nil {
		t.Fatal(err)
	}
	if !added.Applied || added.Result.ID != 11 {
		t.Fatalf("add: %+v", added)
	}
	posts := stack.Posts()
	if len(posts) != 1 {
		t.Fatalf("posts: %+v", posts)
	}
	tags, _ := posts[0]["tags"].([]any)
	if len(tags) != 1 || tags[0] != float64(mockarr.Tags["kids-movies"]) {
		t.Fatalf("the label's tag id did not reach Radarr: %+v", posts[0])
	}
	if posts[0]["rootFolderPath"] != "/kids/movies" {
		t.Fatalf("root folder: %+v", posts[0])
	}

	replay, err := client.AddMedia(ctx, add)
	if err != nil || !replay.NoOp || replay.Applied || len(stack.Posts()) != 1 {
		t.Fatalf("replay: %+v, %v", replay, err)
	}

	// Found right after adding.
	found, err = client.Discover(ctx, "Alien 1979", arr.Movie)
	if err != nil || len(found.Cards) == 0 || found.Cards[0].Ref == nil {
		t.Fatalf("after adding: %+v, %v", found.Cards, err)
	}
	ref := *found.Cards[0].Ref
	details, err := client.Details(ctx, ref)
	if err != nil || details.HasFile || details.IDs.TMDB != 348 || details.Card == nil || details.Card.Overview != "In space." {
		t.Fatalf("details: %+v, %v", details, err)
	}
	merged, err := client.DetailsByQuery(ctx, "Alien 1979")
	if err != nil || merged.Acquisition == nil || merged.Acquisition.ID != ref.ID || merged.Acquisition.AddedAt.IsZero() {
		t.Fatalf("by query: %+v, %v", merged, err)
	}

	// The queue keeps the *arr's case and history lowers it.
	queue, err := client.Queue(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var queueID, delugeID, category string
	for _, row := range queue.Items {
		switch row.Service {
		case arr.Radarr:
			queueID = row.DownloadID
			if row.MediaID != ref.ID || row.SizeBytes != 1000 || row.RemainingBytes != 250 || row.ETASeconds == nil || row.ImportState != "importPending" || len(row.StatusMessages) == 0 {
				t.Errorf("queue row: %+v", row)
			}
		case arr.Deluge:
			delugeID, category = row.ID, row.Category
		}
	}
	history, err := client.History(ctx, ref, time.Now().Add(-48*time.Hour))
	if err != nil || len(history.Items) != 2 || history.Items[0].Event != arr.EventImported {
		t.Fatalf("history: %+v, %v", history, err)
	}
	if !strings.EqualFold(queueID, history.Items[0].DownloadID) || !strings.EqualFold(queueID, delugeID) || queueID == "" {
		t.Fatalf("download ids do not match: queue %q, history %q, deluge %q", queueID, history.Items[0].DownloadID, delugeID)
	}
	if category != "kids-movies" {
		t.Errorf("deluge label: %q", category)
	}

	if res, err := client.TriggerSearch(ctx, ref, -1); err != nil || !res.Applied {
		t.Fatalf("search: %+v, %v", res, err)
	}
	if cal, err := client.Calendar(ctx, 14); err != nil || len(cal.Items) == 0 {
		t.Fatalf("calendar: %+v, %v", cal, err)
	}
	if health, err := client.Health(ctx); err != nil || len(health.Services) == 0 || len(health.Disks.Items) == 0 {
		t.Fatalf("health: %+v, %v", health, err)
	}
	if d, err := client.Diagnose(ctx, ref); err != nil || d.Verdict.Summary == "" {
		t.Fatalf("diagnose: %+v, %v", d, err)
	}

	// Sonarr: add, then monitor and search one more season.
	shows, err := client.Discover(ctx, "Severance", arr.Series)
	if err != nil || len(shows.Items) == 0 || shows.Items[0].IDs.TVDB != 371980 {
		t.Fatalf("discover series: %+v, %v", shows, err)
	}
	added, err = client.AddMedia(ctx, arr.Add{Service: arr.Sonarr, ExternalID: 371980, Tag: "shows", QualityProfile: "HD-1080p", RootFolder: "/tv", Monitor: "lastSeason"})
	if err != nil || !added.Applied {
		t.Fatalf("add series: %+v, %v", added, err)
	}
	series := arr.Ref{Service: arr.Sonarr, ID: "11"}
	merged, err = client.DetailsByQuery(ctx, "Severance 2022")
	if err != nil || len(merged.Seasons) != 2 || merged.Seasons[0].Aired != 2 || merged.Seasons[0].OnDisk != 1 {
		t.Fatalf("seasons: %+v, %v", merged.Seasons, err)
	}
	if res, err := client.MonitorSeason(ctx, series, 2); err != nil || !res.Applied {
		t.Fatalf("monitor: %+v, %v", res, err)
	}
	if res, err := client.TriggerSearch(ctx, series, 2); err != nil || !res.Applied {
		t.Fatalf("season search: %+v, %v", res, err)
	}
}
