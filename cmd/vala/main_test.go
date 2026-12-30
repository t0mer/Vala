package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/health"
)

func run(args ...string) (string, error) {
	var out bytes.Buffer
	root := newRoot(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestVersion(t *testing.T) {
	out, err := run("version")
	if err != nil || !strings.HasPrefix(out, "vala dev ") {
		t.Errorf("%q, %v", out, err)
	}
}

func TestHealthcheck(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	if _, err := run("healthcheck"); err == nil {
		t.Error("want a failure without a heartbeat")
	}
	if err := health.Beat(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := run("healthcheck"); err != nil {
		t.Error(err)
	}
}

func TestCheckReportsAllProblems(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"TELEGRAM_BOT_TOKEN", "APPROVER_CHAT_ID", "ARR_MCP_URL"} {
		t.Setenv(name, "")
	}
	_, err := run("check", "--env-file", "")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"TELEGRAM_BOT_TOKEN", "APPROVER_CHAT_ID", "ARR_MCP_URL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("missing %s in %v", name, err)
		}
	}
	if _, err := run("check", "--env-file", filepath.Join("no", "such")); err == nil {
		t.Error("a missing --env-file must fail")
	}
}
