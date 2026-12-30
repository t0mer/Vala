// Package i18n holds every text Vala says, in Hebrew and English.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

//go:embed he.json en.json
var files embed.FS

// The supported languages.
const (
	He = "he"
	En = "en"
)

var catalog = map[string]map[string]string{
	He: mustLoad(He),
	En: mustLoad(En),
}

func mustLoad(lang string) map[string]string {
	data, err := files.ReadFile(lang + ".json")
	if err != nil {
		panic(err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		panic(fmt.Sprintf("i18n: %s.json: %v", lang, err))
	}
	return m
}

// T returns the text for key in lang, replacing each {name} with the value that
// follows name in args. Values are inserted as they are: the caller escapes
// them for HTML.
func T(lang, key string, args ...any) string {
	m, ok := catalog[lang]
	if !ok {
		m = catalog[En]
	}
	text, ok := m[key]
	if !ok {
		return key
	}
	if len(args) == 0 {
		return text
	}
	pairs := make([]string, 0, len(args))
	for i := 0; i+1 < len(args); i += 2 {
		pairs = append(pairs, fmt.Sprintf("{%v}", args[i]), fmt.Sprint(args[i+1]))
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// Detect returns the language of a message: Hebrew if it holds any Hebrew
// letter, English if it holds Latin letters, and def otherwise. A leading
// command is not counted.
func Detect(text, def string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "/") {
		_, text, _ = strings.Cut(text, " ")
	}
	latin := false
	for _, r := range text {
		if unicode.Is(unicode.Hebrew, r) {
			return He
		}
		if unicode.Is(unicode.Latin, r) {
			latin = true
		}
	}
	if latin {
		return En
	}
	return def
}

// Isolate wraps outside text, such as a title, so that its direction does not
// disturb the sentence around it.
func Isolate(s string) string {
	return "\u2068" + s + "\u2069"
}
