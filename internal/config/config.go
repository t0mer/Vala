// Package config reads and validates Vala's settings. The environment,
// optionally filled from an env file, is the only source.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	// The container image has no time zone database.
	_ "time/tzdata"
)

// Secret is a string that never prints itself.
type Secret string

const redacted = "[redacted]"

// String hides the value from fmt.
func (Secret) String() string { return redacted }

// GoString hides the value from %#v.
func (Secret) GoString() string { return redacted }

// LogValue hides the value from slog.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText hides the value from encoders.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Reveal returns the real value.
func (s Secret) Reveal() string { return string(s) }

// Config holds every setting.
type Config struct {
	TelegramToken  Secret
	AllowedChatIDs []int64
	ApproverChatID int64

	ArrURL   string
	ArrToken Secret

	AnthropicKey   Secret
	AnthropicModel string

	LabelsMovies     []string
	LabelsShows      []string
	LabelRootFolders map[string]string

	QualityProfileMovies string
	QualityProfileShows  string
	RootFolderMovies     string
	RootFolderShows      string

	// BotName is what the bot calls itself.
	BotName          string
	DefaultLanguage  string
	MinFreeGB        int
	RequestExpiry    time.Duration
	ProgressInterval time.Duration // zero turns live progress off
	RateLimitPerHour int
	LLMDailyLimit    int
	DataDir          string
	TZ               string
	Location         *time.Location
	LogLevel         slog.Level
}

// Allowed reports whether the chat may use the bot. The approver always may.
func (c *Config) Allowed(chatID int64) bool {
	return chatID == c.ApproverChatID || slices.Contains(c.AllowedChatIDs, chatID)
}

// DefaultModel is used when ANTHROPIC_MODEL is not set.
const DefaultModel = "claude-haiku-5-5"

// Tags are lowercased by the *arrs and limited to these characters.
var labelPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

type loader struct {
	env  map[string]string
	errs []error
}

func (l *loader) fail(name, format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf("%s: %s", name, fmt.Sprintf(format, args...)))
}

func (l *loader) str(name, def string) string {
	if v := strings.TrimSpace(l.env[name]); v != "" {
		return v
	}
	return def
}

func (l *loader) secret(name string) Secret {
	value := strings.TrimSpace(l.env[name])
	file := strings.TrimSpace(l.env[name+"_FILE"])
	switch {
	case value != "" && file != "":
		l.fail(name, "set either %s or %s_FILE, not both", name, name)
		return ""
	case file != "":
		// The operator chooses the file.
		data, err := os.ReadFile(file) // #nosec G304 G703
		if err != nil {
			// The path is not secret, but do not echo it in case a
			// secret was pasted into the wrong variable.
			l.fail(name+"_FILE", "cannot read the file")
			return ""
		}
		value = strings.TrimSpace(string(data))
		if value == "" {
			l.fail(name+"_FILE", "the file is empty")
			return ""
		}
	case value == "":
		l.fail(name, "required")
	}
	return Secret(value)
}

func (l *loader) integer(name string, def, minimum int) int {
	raw := l.str(name, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		l.fail(name, "must be a whole number")
		return def
	}
	if n < minimum {
		l.fail(name, "must be at least %d", minimum)
		return def
	}
	return n
}

func (l *loader) list(name string) []string {
	var out []string
	for _, part := range strings.Split(l.env[name], ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (l *loader) labels(name string) []string {
	var out []string
	for _, label := range l.list(name) {
		switch {
		case !labelPattern.MatchString(label):
			l.fail(name, "label %q may hold only lowercase letters, digits and hyphens", label)
		case slices.Contains(out, label):
			l.fail(name, "label %q is listed twice", label)
		default:
			out = append(out, label)
		}
	}
	return out
}

func (l *loader) chatIDs(name string) []int64 {
	var out []int64
	parts := l.list(name)
	if len(parts) == 0 {
		l.fail(name, "required")
	}
	for i, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id == 0 {
			l.fail(name, "entry %d is not a chat id", i+1)
			continue
		}
		out = append(out, id)
	}
	return out
}

// Load validates env and returns every problem at once. Errors name the
// variable and never include a secret.
func Load(env map[string]string) (*Config, error) {
	l := &loader{env: env}
	c := &Config{
		TelegramToken:  l.secret("TELEGRAM_BOT_TOKEN"),
		ArrToken:       l.secret("ARR_MCP_TOKEN"),
		AnthropicKey:   l.secret("ANTHROPIC_API_KEY"),
		AllowedChatIDs: l.chatIDs("ALLOWED_CHAT_IDS"),
		AnthropicModel: l.str("ANTHROPIC_MODEL", DefaultModel),

		QualityProfileMovies: l.str("QUALITY_PROFILE_MOVIES", ""),
		QualityProfileShows:  l.str("QUALITY_PROFILE_SHOWS", ""),
		RootFolderMovies:     l.str("ROOT_FOLDER_MOVIES", ""),
		RootFolderShows:      l.str("ROOT_FOLDER_SHOWS", ""),
	}

	if raw := l.str("APPROVER_CHAT_ID", ""); raw == "" {
		l.fail("APPROVER_CHAT_ID", "required")
	} else if id, err := strconv.ParseInt(raw, 10, 64); err != nil || id <= 0 {
		l.fail("APPROVER_CHAT_ID", "must be one private chat id, a positive number")
	} else {
		c.ApproverChatID = id
	}

	c.ArrURL = l.str("ARR_MCP_URL", "")
	if c.ArrURL == "" {
		l.fail("ARR_MCP_URL", "required")
	} else if u, err := url.Parse(c.ArrURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		l.fail("ARR_MCP_URL", "must be a full http or https URL")
	} else if u.User != nil {
		l.fail("ARR_MCP_URL", "must not hold credentials; use ARR_MCP_TOKEN")
	} else if !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/mcp") {
		l.fail("ARR_MCP_URL", "must include the /mcp path")
	}

	c.LabelsMovies = l.labels("LABELS_MOVIES")
	c.LabelsShows = l.labels("LABELS_SHOWS")
	if len(l.list("LABELS_MOVIES")) == 0 && len(l.list("LABELS_SHOWS")) == 0 {
		l.fail("LABELS_MOVIES", "set LABELS_MOVIES, LABELS_SHOWS or both")
	}

	c.LabelRootFolders = map[string]string{}
	for i, pair := range l.list("LABEL_ROOT_FOLDERS") {
		label, path, ok := strings.Cut(pair, "=")
		label, path = strings.TrimSpace(label), strings.TrimSpace(path)
		switch {
		case !ok || label == "" || path == "":
			l.fail("LABEL_ROOT_FOLDERS", "entry %d must be label=/path", i+1)
		case !slices.Contains(c.LabelsMovies, label) && !slices.Contains(c.LabelsShows, label):
			l.fail("LABEL_ROOT_FOLDERS", "label %q is in neither LABELS_MOVIES nor LABELS_SHOWS", label)
		case c.LabelRootFolders[label] != "":
			l.fail("LABEL_ROOT_FOLDERS", "label %q is listed twice", label)
		default:
			c.LabelRootFolders[label] = path
		}
	}

	c.BotName = strings.TrimSpace(l.str("BOT_NAME", "Vala"))
	if c.BotName == "" || utf8.RuneCountInString(c.BotName) > 64 || strings.ContainsFunc(c.BotName, unicode.IsControl) {
		l.fail("BOT_NAME", "must be 1 to 64 characters on one line")
	}

	c.DefaultLanguage = strings.ToLower(l.str("DEFAULT_LANGUAGE", "he"))
	if c.DefaultLanguage != "he" && c.DefaultLanguage != "en" {
		l.fail("DEFAULT_LANGUAGE", "must be he or en")
	}

	c.MinFreeGB = l.integer("MIN_FREE_GB", 50, 0)
	c.RequestExpiry = time.Duration(l.integer("REQUEST_EXPIRY_HOURS", 72, 1)) * time.Hour
	progress := l.integer("PROGRESS_INTERVAL_SECONDS", 15, 0)
	if progress > 0 && progress < 10 {
		l.fail("PROGRESS_INTERVAL_SECONDS", "must be 0 (off) or at least 10")
	}
	c.ProgressInterval = time.Duration(progress) * time.Second
	c.RateLimitPerHour = l.integer("RATE_LIMIT_PER_HOUR", 20, 1)
	c.LLMDailyLimit = l.integer("LLM_DAILY_LIMIT", 500, 0)
	c.DataDir = l.str("DATA_DIR", "./data")

	c.TZ = l.str("TZ", "Asia/Jerusalem")
	loc, err := time.LoadLocation(c.TZ)
	if err != nil {
		l.fail("TZ", "unknown time zone")
		loc = time.UTC
	}
	c.Location = loc

	if err := c.LogLevel.UnmarshalText([]byte(l.str("LOG_LEVEL", "info"))); err != nil {
		l.fail("LOG_LEVEL", "must be debug, info, warn or error")
	}

	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return c, nil
}
