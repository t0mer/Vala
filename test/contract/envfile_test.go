//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/t0mer/vala/internal/config"
)

// Compose and the standalone binary must read an env file the same way.
func TestEnvFileMatchesCompose(t *testing.T) {
	dir := t.TempDir()
	envFile := strings.Join([]string{
		"# comment",
		"PLAIN=value",
		`DOUBLE="quo ted # not a comment"`,
		`SINGLE='sin$gle = and #'`,
		"EQUALS=a=b=c",
		"HASH_INSIDE=abc#def",
		"TRAILING=abc # comment",
		"EMPTY=",
		`ESCAPED="a\tb"`,
		"DOLLAR=cost$$5",
		"",
	}, "\n")
	compose := "services:\n  vala:\n    image: scratch\n    env_file: vala.env\n"
	for name, content := range map[string]string{"vala.env": envFile, "compose.yml": compose} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("docker", "compose", "-f", filepath.Join(dir, "compose.yml"), "config", "--format", "json") // #nosec G204
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config: %v", err)
	}
	var parsed struct {
		Services map[string]struct {
			Environment map[string]string `json:"environment"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	ours, _, err := config.Environment(filepath.Join(dir, "vala.env"), nil)
	if err != nil {
		t.Fatal(err)
	}
	theirs := parsed.Services["vala"].Environment
	if len(theirs) == 0 || len(theirs) != len(ours) {
		t.Fatalf("compose read %d values, vala %d", len(theirs), len(ours))
	}
	for k, want := range theirs {
		// config prints a literal $ as $$ so that its output can be read again.
		want = strings.ReplaceAll(want, "$$", "$")
		if ours[k] != want {
			t.Errorf("%s: vala %q, compose %q", k, ours[k], want)
		}
	}
}
