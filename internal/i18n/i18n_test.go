package i18n

import (
	"regexp"
	"slices"
	"testing"
)

func TestNoMissingTranslations(t *testing.T) {
	placeholder := regexp.MustCompile(`\{[a-z_]+\}`)
	for _, pair := range [][2]string{{He, En}, {En, He}} {
		from, to := pair[0], pair[1]
		for key, text := range catalog[from] {
			other, ok := catalog[to][key]
			if !ok || other == "" {
				t.Errorf("%s: key %q is missing", to, key)
				continue
			}
			a := placeholder.FindAllString(text, -1)
			b := placeholder.FindAllString(other, -1)
			slices.Sort(a)
			slices.Sort(b)
			if !slices.Equal(a, b) {
				t.Errorf("key %q: placeholders differ: %v and %v", key, a, b)
			}
		}
	}
}

func TestDetect(t *testing.T) {
	cases := []struct{ text, want string }{
		{"תוריד את חולית", He},
		{"get Dune", En},
		{"/movie חולית", He},
		{"/movie Dune", En},
		{"/help", He},
		{"1984", He},
	}
	for _, c := range cases {
		if got := Detect(c.text, He); got != c.want {
			t.Errorf("Detect(%q) = %s, want %s", c.text, got, c.want)
		}
	}
}

func TestT(t *testing.T) {
	got := T(En, "your_chat_id", "id", 42)
	if got != "This chat's id is <code>42</code>." {
		t.Errorf("got %q", got)
	}
	if T(En, "no_such_key") != "no_such_key" {
		t.Error("a missing key returns itself")
	}
}
