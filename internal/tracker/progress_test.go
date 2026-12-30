package tracker

import (
	"testing"

	"github.com/t0mer/vala/internal/arr"
)

func eta(n int64) *int64 { return &n }

func row(id, download string, size, remaining int64) arr.QueueItem {
	return arr.QueueItem{Service: arr.Sonarr, ID: id, MediaID: "7", DownloadID: download,
		Status: "downloading", SizeBytes: size, RemainingBytes: remaining, ETASeconds: eta(60)}
}

func TestSeasonPackCountedOnce(t *testing.T) {
	queue := []arr.QueueItem{row("1", "ABC", 1000, 400), row("2", "abc", 1000, 400), row("3", "ABC", 1000, 400)}
	p, ok := Summarize(queue, arr.Sonarr, "7")
	if !ok || p.Downloads != 1 || p.Size != 1000 || p.Percent() != 60 || p.ETA != 60 {
		t.Fatalf("%+v %d", p, p.Percent())
	}
}

func TestDelugeRowPreferred(t *testing.T) {
	queue := []arr.QueueItem{
		row("1", "ABC", 1000, 900),
		{Service: arr.Deluge, ID: "abc", SizeBytes: 1000, RemainingBytes: 100, ETASeconds: eta(5), Status: "downloading"},
	}
	p, _ := Summarize(queue, arr.Sonarr, "7")
	if p.Percent() != 90 || p.ETA != 5 {
		t.Fatalf("%+v", p)
	}
}

func TestPhasesAndMissingSizes(t *testing.T) {
	paused := row("1", "a", 100, 50)
	paused.Status = "paused"
	queued := row("1", "a", 100, 100)
	queued.Status = "queued"
	stalled := row("1", "a", 100, 50)
	stalled.ErrorMessage = "The download is stalled with no connections"
	done := row("1", "a", 100, 0)
	for want, r := range map[string]arr.QueueItem{PhasePaused: paused, PhaseQueued: queued, PhaseStalled: stalled, PhaseImporting: done} {
		p, _ := Summarize([]arr.QueueItem{r}, arr.Sonarr, "7")
		if p.Phase != want {
			t.Errorf("got %s, want %s", p.Phase, want)
		}
	}
	p, _ := Summarize([]arr.QueueItem{row("1", "a", 0, 0), row("2", "b", 100, 50)}, arr.Sonarr, "7")
	if p.Sized || p.Percent() != 0 || p.Downloads != 2 {
		t.Errorf("%+v", p)
	}
	if _, ok := Summarize([]arr.QueueItem{paused}, arr.Sonarr, "8"); ok {
		t.Error("another item's rows must not count")
	}
}
