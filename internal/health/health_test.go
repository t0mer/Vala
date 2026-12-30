package health

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	if Check(dir) == nil {
		t.Error("no heartbeat must fail")
	}
	if err := Beat(dir); err != nil {
		t.Fatal(err)
	}
	if err := Check(dir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-MaxAge - time.Second)
	if err := os.Chtimes(filepath.Join(dir, fileName), old, old); err != nil {
		t.Fatal(err)
	}
	if Check(dir) == nil {
		t.Error("an old heartbeat must fail")
	}
}
