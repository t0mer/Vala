// Package health keeps the heartbeat file that the healthcheck reads.
package health

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MaxAge is how old the heartbeat may be before the bot counts as unhealthy.
const MaxAge = 3 * time.Minute

const fileName = "heartbeat"

// Beat records a successful Telegram poll in dir.
func Beat(dir string) error {
	now := []byte(time.Now().UTC().Format(time.RFC3339) + "\n")
	if err := os.WriteFile(filepath.Join(dir, fileName), now, 0o600); err != nil {
		return fmt.Errorf("writing heartbeat: %w", err)
	}
	return nil
}

// Check fails when the heartbeat in dir is missing or older than MaxAge.
func Check(dir string) error {
	info, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil {
		return fmt.Errorf("no heartbeat: %w", err)
	}
	if age := time.Since(info.ModTime()); age > MaxAge {
		return fmt.Errorf("last Telegram poll was %s ago", age.Round(time.Second))
	}
	return nil
}
