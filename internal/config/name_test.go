package config

import (
	"strings"
	"testing"
)

func TestBotName(t *testing.T) {
	env := func(name string) map[string]string {
		m := map[string]string{
			"TELEGRAM_BOT_TOKEN": "1:x", "ALLOWED_CHAT_IDS": "1", "APPROVER_CHAT_ID": "1", "ARR_MCP_URL": "http://arr/mcp",
			"ARR_MCP_TOKEN": "x", "ANTHROPIC_API_KEY": "x", "LABELS_MOVIES": "movies",
		}
		if name != "" {
			m["BOT_NAME"] = name
		}
		return m
	}
	for name, want := range map[string]string{"": "Vala", "   ": "Vala", " Jarvis ": "Jarvis"} {
		m := env(name)
		c, err := Load(m)
		if err != nil || c.BotName != want {
			t.Errorf("%q: %v %v", name, c, err)
		}
	}
	for _, name := range []string{"two\nlines", strings.Repeat("x", 65)} {
		m := env(name)
		if _, err := Load(m); err == nil || !strings.Contains(err.Error(), "BOT_NAME") {
			t.Errorf("%q: %v", name, err)
		}
	}
}
