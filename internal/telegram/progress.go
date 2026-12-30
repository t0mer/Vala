package telegram

import (
	"fmt"
	"strings"
	"time"

	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/tracker"
)

// progressLine is the bar, the sizes and the time left, or a word when there is
// no bar to show.
func progressLine(lang string, p tracker.Progress) string {
	var lines []string
	if p.Phase != tracker.PhaseDownloading {
		lines = append(lines, i18n.T(lang, "phase_"+p.Phase))
	}
	if p.Sized && p.Size > 0 && p.Phase != tracker.PhaseImporting {
		percent := p.Percent()
		filled := percent / 10
		lines = append(lines, fmt.Sprintf("%s%s %d%%", strings.Repeat("▓", filled), strings.Repeat("░", 10-filled), percent))
		detail := i18n.T(lang, "progress_size", "done", fmt.Sprintf("%.1f", gigabytes(p.Size-p.Remaining)), "total", fmt.Sprintf("%.1f", gigabytes(p.Size)))
		if p.ETA > 0 {
			detail += " · " + i18n.T(lang, "progress_left", "time", left(lang, time.Duration(p.ETA)*time.Second))
		}
		lines = append(lines, detail)
	}
	if len(lines) == 0 {
		lines = append(lines, i18n.T(lang, "phase_downloading"))
	}
	return strings.Join(lines, "\n")
}

func gigabytes(n int64) float64 { return float64(n) / (1 << 30) }

func left(lang string, d time.Duration) string {
	minutes := int(max(d.Round(time.Minute), time.Minute) / time.Minute)
	if minutes < 60 {
		return i18n.T(lang, "minutes", "count", minutes)
	}
	return i18n.T(lang, "hours_minutes", "hours", minutes/60, "minutes", minutes%60)
}
