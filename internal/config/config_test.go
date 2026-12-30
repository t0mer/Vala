package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func valid() map[string]string {
	return map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:telegram-secret",
		"ALLOWED_CHAT_IDS":   "111, -100222",
		"APPROVER_CHAT_ID":   "333",
		"ARR_MCP_URL":        "http://arr-mcp:6060/mcp",
		"ARR_MCP_TOKEN":      "arr-secret",
		"ANTHROPIC_API_KEY":  "anthropic-secret",
		"LABELS_MOVIES":      "movies,kids-movies",
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(valid())
	if err != nil {
		t.Fatal(err)
	}
	if c.AnthropicModel != DefaultModel || c.DefaultLanguage != "he" || c.MinFreeGB != 50 ||
		c.RequestExpiry != 72*time.Hour || c.ProgressInterval != 15*time.Second ||
		c.RateLimitPerHour != 20 || c.LLMDailyLimit != 500 || c.DataDir != "./data" ||
		c.TZ != "Asia/Jerusalem" {
		t.Errorf("unexpected defaults: %+v", c)
	}
	for _, id := range []int64{111, -100222, 333} {
		if !c.Allowed(id) {
			t.Errorf("chat %d should be allowed", id)
		}
	}
	if c.Allowed(444) {
		t.Error("chat 444 should not be allowed")
	}
}

func TestLoadReportsEveryProblemWithoutSecrets(t *testing.T) {
	env := map[string]string{
		"TELEGRAM_BOT_TOKEN":        "123:telegram-secret",
		"TELEGRAM_BOT_TOKEN_FILE":   "/nope",
		"ALLOWED_CHAT_IDS":          "abc",
		"APPROVER_CHAT_ID":          "-100",
		"ARR_MCP_URL":               "arr-mcp:6060",
		"LABELS_MOVIES":             "Movies",
		"LABEL_ROOT_FOLDERS":        "other=/x,broken",
		"DEFAULT_LANGUAGE":          "fr",
		"PROGRESS_INTERVAL_SECONDS": "5",
		"MIN_FREE_GB":               "lots",
		"TZ":                        "Mars/Olympus",
		"LOG_LEVEL":                 "loud",
	}
	_, err := Load(env)
	if err == nil {
		t.Fatal("want errors")
	}
	msg := err.Error()
	for _, name := range []string{
		"TELEGRAM_BOT_TOKEN", "ARR_MCP_TOKEN", "ANTHROPIC_API_KEY", "ALLOWED_CHAT_IDS",
		"APPROVER_CHAT_ID", "ARR_MCP_URL", "LABELS_MOVIES", "LABEL_ROOT_FOLDERS",
		"DEFAULT_LANGUAGE", "PROGRESS_INTERVAL_SECONDS", "MIN_FREE_GB", "TZ", "LOG_LEVEL",
	} {
		if !strings.Contains(msg, name) {
			t.Errorf("error does not name %s:\n%s", name, msg)
		}
	}
	if strings.Contains(msg, "telegram-secret") {
		t.Errorf("error leaks a secret:\n%s", msg)
	}
}

func TestSecretNeverPrints(t *testing.T) {
	c, err := Load(valid())
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{fmt.Sprint(c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c)} {
		if strings.Contains(out, "-secret") {
			t.Errorf("secret printed: %s", out)
		}
	}
}

func TestSecretFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := valid()
	delete(env, "ARR_MCP_TOKEN")
	env["ARR_MCP_TOKEN_FILE"] = path
	c, err := Load(env)
	if err != nil {
		t.Fatal(err)
	}
	if c.ArrToken.Reveal() != "from-file" {
		t.Errorf("got %q", c.ArrToken.Reveal())
	}
}

func TestLabelsRequired(t *testing.T) {
	env := valid()
	env["LABELS_MOVIES"] = ""
	if _, err := Load(env); err == nil {
		t.Fatal("want an error with no labels at all")
	}
	env["LABELS_SHOWS"] = "shows"
	c, err := Load(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.LabelsMovies) != 0 {
		t.Error("an empty LABELS_MOVIES disables films")
	}
}

// fileFixture holds the values that dotenv parsers most often disagree on.
const fileFixture = `# a comment
PLAIN=value
DOUBLE="quo ted # not a comment"
SINGLE='sin$gle = and #'
EQUALS=a=b=c
HASH_INSIDE=abc#def
TRAILING=abc # comment
export EXPORTED=yes
EMPTY=
WINS=from-file
`

var fileWant = map[string]string{
	"PLAIN":       "value",
	"DOUBLE":      "quo ted # not a comment",
	"SINGLE":      "sin$gle = and #",
	"EQUALS":      "a=b=c",
	"HASH_INSIDE": "abc#def",
	"TRAILING":    "abc",
	"EXPORTED":    "yes",
	"EMPTY":       "",
	"WINS":        "from-environment",
}

func TestEnvironmentReadsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vala.env")
	if err := os.WriteFile(path, []byte(fileFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	env, file, err := Environment(path, []string{"WINS=from-environment"})
	if err != nil {
		t.Fatal(err)
	}
	if file != path {
		t.Errorf("file = %q", file)
	}
	for k, want := range fileWant {
		if got, ok := env[k]; !ok || got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestEnvironmentMissingFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, file, err := Environment("", nil); err != nil || file != "" {
		t.Errorf("default .env is optional: file=%q err=%v", file, err)
	}
	if _, _, err := Environment("nope.env", nil); err == nil {
		t.Error("an explicit --env-file must exist")
	}
}

func TestEnvironmentParseErrorHidesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.env")
	if err := os.WriteFile(path, []byte("TOKEN=\"super-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := Environment(path, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Errorf("leaks content: %v", err)
	}
}
