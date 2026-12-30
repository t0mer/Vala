package arr

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"
)

// The sources of search_media.
const (
	sourceDiscover = "discover"
	sourceLibrary  = "library"
)

func (c *Client) search(ctx context.Context, source, query, kind string, limit int) (Search, error) {
	args := map[string]any{"query": query, "source": source, "limit": limit}
	if kind != "" {
		args["kind"] = kind
	}
	var out Search
	err := c.call(ctx, toolSearch, args, &out, &out.Cards)
	return out, err
}

// Discover looks a title up in the metadata databases. An empty kind searches
// every kind.
func (c *Client) Discover(ctx context.Context, query, kind string) (Search, error) {
	// Every instance answers for itself, so one title takes several rows.
	return c.search(ctx, sourceDiscover, query, kind, 50)
}

// Library searches what the *arrs and the media server already have.
func (c *Client) Library(ctx context.Context, query, kind string) (Search, error) {
	return c.search(ctx, sourceLibrary, query, kind, 100)
}

// Details reads one managed item.
func (c *Client) Details(ctx context.Context, ref Ref) (Details, error) {
	var out Details
	var cards []Card
	err := c.call(ctx, toolDetails, target(map[string]any{"id": ref.ID}, ref.Service), &out, &cards)
	if err == nil && len(cards) > 0 {
		out.Card = &cards[0]
	}
	return out, err
}

// Episodes reads a series with every episode of it, in one instance.
func (c *Client) Episodes(ctx context.Context, ref Ref) (Details, error) {
	var out Details
	err := c.call(ctx, toolDetails, target(map[string]any{"id": ref.ID, "detail": "full", "limit": 500}, ref.Service), &out, nil)
	return out, err
}

// DetailsByQuery reads the merged record of a library title, which is the only
// form with season counts.
func (c *Client) DetailsByQuery(ctx context.Context, query string) (Merged, error) {
	var out Merged
	err := c.call(ctx, toolDetails, map[string]any{"query": query}, &out, nil)
	return out, err
}

// Queue reads every download. With full, Deluge's own rows and labels are
// included.
func (c *Client) Queue(ctx context.Context, full bool) (Queue, error) {
	args := map[string]any{"limit": 500}
	if full {
		args["detail"] = "full"
	}
	var out Queue
	err := c.call(ctx, toolQueue, args, &out, nil)
	return out, err
}

// History reads an item's events, newest first, from since's day on.
func (c *Client) History(ctx context.Context, ref Ref, since time.Time) (History, error) {
	args := target(map[string]any{"id": ref.ID, "limit": 500}, ref.Service)
	if !since.IsZero() {
		args["since"] = since.UTC().Format(time.DateOnly)
	}
	var out History
	err := c.call(ctx, toolHistory, args, &out, nil)
	return out, err
}

// Options reads the profiles, root folders and tags of a service.
func (c *Client) Options(ctx context.Context, service string) (Options, error) {
	var out Options
	err := c.call(ctx, toolOptions, target(map[string]any{}, service), &out, nil)
	return out, err
}

// Calendar reads what is due in the next days.
func (c *Client) Calendar(ctx context.Context, days int) (Calendar, error) {
	var out Calendar
	err := c.call(ctx, toolCalendar, map[string]any{"days_back": 0, "days_ahead": days, "limit": 500}, &out, nil)
	return out, err
}

// Health reads the state of every service.
func (c *Client) Health(ctx context.Context) (Health, error) {
	var out Health
	err := c.call(ctx, toolHealth, map[string]any{}, &out, nil)
	return out, err
}

// Diagnose asks why an item is not playable.
func (c *Client) Diagnose(ctx context.Context, ref Ref) (Diagnosis, error) {
	var out Diagnosis
	err := c.call(ctx, toolDiagnose, target(map[string]any{"id": ref.ID}, ref.Service), &out, nil)
	return out, err
}

// Add says what to add and how.
type Add struct {
	Service        string
	ExternalID     int
	QualityProfile string
	RootFolder     string
	Tag            string
	// Monitor is for series: all, lastSeason or future.
	Monitor string
}

// ErrNotApplied means a confirmed write was not carried out.
var ErrNotApplied = errors.New("the change was not applied")

// write previews a change and confirms it at once: the token lives five minutes
// and is used only here. A result with NoOp means there was nothing to do.
func (c *Client) write(ctx context.Context, tool string, args map[string]any) (WriteResult, error) {
	var preview WriteResult
	if err := c.call(ctx, tool, args, &preview, nil); err != nil {
		return preview, err
	}
	if preview.NoOp {
		return preview, nil
	}
	if !preview.Permission.Allowed {
		return preview, &ToolError{Tool: tool, Message: strings.TrimSpace("permission denied: " + preview.Permission.Reason + " " + preview.Permission.Remedy)}
	}
	if preview.ConfirmToken == "" {
		return preview, fmt.Errorf("%w: %s gave no confirmation token", ErrNotApplied, tool)
	}
	confirmed := maps.Clone(args)
	confirmed["confirm"] = preview.ConfirmToken
	var out WriteResult
	if err := c.call(ctx, tool, confirmed, &out, nil); err != nil {
		return out, err
	}
	if !out.Applied && !out.NoOp {
		return out, fmt.Errorf("%w: %s: %s", ErrNotApplied, tool, out.ConfirmError)
	}
	return out, nil
}

// AddMedia adds a film or series with the label as its tag.
func (c *Client) AddMedia(ctx context.Context, a Add) (WriteResult, error) {
	args := target(map[string]any{
		"external_id": strconv.Itoa(a.ExternalID),
		"tags":        []string{a.Tag},
	}, a.Service)
	if a.QualityProfile != "" {
		args["quality_profile"] = a.QualityProfile
	}
	if a.RootFolder != "" {
		args["root_folder"] = a.RootFolder
	}
	if a.Monitor != "" {
		args["monitor"] = a.Monitor
	}
	return c.write(ctx, toolAdd, args)
}

// MonitorSeason turns monitoring on for one season of a managed series. It does
// not search.
func (c *Client) MonitorSeason(ctx context.Context, ref Ref, season int) (WriteResult, error) {
	return c.write(ctx, toolMonitoring, target(map[string]any{
		"id": ref.ID, "season": season, "monitored": true,
	}, ref.Service))
}

// TriggerSearch asks the *arr to search. A season below zero means the whole
// item.
func (c *Client) TriggerSearch(ctx context.Context, ref Ref, season int) (WriteResult, error) {
	args := target(map[string]any{"id": ref.ID}, ref.Service)
	if season >= 0 {
		args["season"] = season
	}
	return c.write(ctx, toolTrigger, args)
}
