package arr

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestAllowlist(t *testing.T) {
	want := []string{
		"add_media", "diagnose_media", "get_calendar", "get_history", "get_instance_options",
		"get_media_details", "get_queue", "get_stack_health", "search_media", "set_monitoring",
		"trigger_search",
	}
	var got []string
	for name := range allowedTools {
		got = append(got, name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("allowlist changed: %v", got)
	}
	c := New("http://127.0.0.1:1/mcp", "t")
	for _, name := range []string{"delete_media", "remove_from_queue", "get_library", ""} {
		if err := c.call(context.Background(), name, nil, nil, nil); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%q: %v", name, err)
		}
	}
}
