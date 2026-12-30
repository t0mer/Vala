package arr

import (
	"regexp"
	"strings"
)

var fencePattern = regexp.MustCompile(`<<untrusted:[^>]*>>([\s\S]*?)<</(?:untrusted)?>>`)

// arr-mcp writes angle brackets inside fenced text as these six characters.
var brackets = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">")

// Unfence removes arr-mcp's markers around outside text. The result is still
// untrusted and must be escaped before it is shown.
func Unfence(s string) string {
	if !strings.Contains(s, "<<untrusted:") && !strings.Contains(s, `\u00`) {
		return s
	}
	return brackets.Replace(fencePattern.ReplaceAllString(s, "$1"))
}

// unfenceAll unfences every string in a decoded JSON value.
func unfenceAll(v any) any {
	switch t := v.(type) {
	case string:
		return Unfence(t)
	case []any:
		for i := range t {
			t[i] = unfenceAll(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = unfenceAll(t[k])
		}
	}
	return v
}
