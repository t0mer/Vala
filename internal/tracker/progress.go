// Package tracker follows downloads and tells people how they are going.
package tracker

import (
	"strings"

	"github.com/t0mer/vala/internal/arr"
)

// The phases of a download.
const (
	PhaseDownloading = "downloading"
	PhaseQueued      = "queued"
	PhasePaused      = "paused"
	PhaseStalled     = "stalled"
	PhaseImporting   = "importing"
)

// Progress is the state of everything downloading for one title.
type Progress struct {
	// Downloads counts distinct downloads; a season pack is one.
	Downloads int
	Phase     string
	Size      int64
	Remaining int64
	// Sized is false when a size is missing, so no percentage can be shown.
	Sized bool
	// ETA is in seconds, or -1 when unknown.
	ETA int64
}

// Percent is how much is downloaded, from 0 to 100.
func (p Progress) Percent() int {
	if !p.Sized || p.Size <= 0 {
		return 0
	}
	done := p.Size - p.Remaining
	return int(min(max(done*100/p.Size, 0), 100))
}

// Summarize adds up the queue rows of one item. It reports false when nothing
// of the item is in the queue. Deluge's own rows are preferred when present,
// as the *arrs refresh their numbers only about once a minute.
func Summarize(queue []arr.QueueItem, service, mediaID string) (Progress, bool) {
	torrents := map[string]arr.QueueItem{}
	for _, row := range queue {
		if row.Service == arr.Deluge {
			torrents[strings.ToLower(row.ID)] = row
		}
	}

	p := Progress{Sized: true, ETA: -1}
	seen := map[string]bool{}
	phases := map[string]bool{}
	for _, row := range queue {
		if row.Service != service || row.MediaID != mediaID {
			continue
		}
		key := strings.ToLower(row.DownloadID)
		if key == "" {
			key = "row:" + row.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		p.Downloads++

		numbers := row
		torrent, ok := torrents[key]
		if ok && torrent.SizeBytes > 0 {
			numbers = torrent
		}
		if numbers.SizeBytes <= 0 {
			p.Sized = false
		} else {
			p.Size += numbers.SizeBytes
			p.Remaining += numbers.RemainingBytes
		}
		if numbers.ETASeconds != nil && *numbers.ETASeconds > p.ETA && *numbers.ETASeconds >= 0 {
			p.ETA = *numbers.ETASeconds
		}
		phases[phase(row, torrent, numbers)] = true
	}
	if p.Downloads == 0 {
		return Progress{}, false
	}
	// The most active phase speaks for the whole title.
	for _, name := range []string{PhaseDownloading, PhaseStalled, PhaseQueued, PhasePaused, PhaseImporting} {
		if phases[name] {
			p.Phase = name
			break
		}
	}
	return p, true
}

func phase(row, torrent, numbers arr.QueueItem) string {
	status := strings.ToLower(row.Status)
	torrentStatus := strings.ToLower(torrent.Status)
	switch {
	case numbers.SizeBytes > 0 && numbers.RemainingBytes == 0:
		return PhaseImporting
	case status == "paused" || torrentStatus == "paused":
		return PhasePaused
	case status == "queued" || status == "delay" || torrentStatus == "queued":
		return PhaseQueued
	case strings.Contains(strings.ToLower(row.ErrorMessage), "stalled"):
		return PhaseStalled
	}
	return PhaseDownloading
}
