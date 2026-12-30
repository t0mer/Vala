package request

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/store"
)

// A request's scope is what to monitor when a series is added (ScopeAll,
// ScopeLatest or ScopeFuture), or the seasons wanted of a series that is
// already managed.
const seasonsPrefix = "season:"

// SeasonScope is the scope for particular seasons of a managed series.
func SeasonScope(seasons []int) string {
	sorted := slices.Compact(slices.Sorted(slices.Values(seasons)))
	parts := make([]string, len(sorted))
	for i, n := range sorted {
		parts[i] = strconv.Itoa(n)
	}
	return seasonsPrefix + strings.Join(parts, ",")
}

// SeasonsOf returns the particular seasons a request is for, or nil.
func SeasonsOf(r store.Request) []int {
	list, ok := strings.CutPrefix(r.Scope, seasonsPrefix)
	if !ok {
		return nil
	}
	var out []int
	for part := range strings.SplitSeq(list, ",") {
		if n, err := strconv.Atoi(part); err == nil && n >= 0 {
			out = append(out, n)
		}
	}
	return out
}

// MissingSeasons are the seasons with aired episodes that are not there.
// Specials do not count.
func MissingSeasons(seasons []arr.Season) []int {
	var out []int
	for _, s := range seasons {
		if s.Season > 0 && s.OnDisk < s.Aired {
			out = append(out, s.Season)
		}
	}
	return out
}

// Choose records on a draft which part of a series is wanted.
func (s *Service) Choose(ctx context.Context, id int64, scope string) error {
	_, err := s.store.Update(ctx, id, []string{Draft}, func(r *store.Request) (store.Change, error) {
		r.Scope = scope
		if seasons := SeasonsOf(*r); len(seasons) == 1 {
			r.Season = seasons[0]
		}
		return store.Change{}, nil
	})
	return err
}

// seasonsInstead carries out an approved add of a series that turns out to be
// there already, by monitoring and searching the seasons that were approved.
func (s *Service) seasonsInstead(ctx context.Context, r store.Request, m Media) (store.Request, error) {
	ref, err := s.findItem(ctx, r, m)
	if err == nil && ref == nil {
		err = errors.New("the title is reported as existing but cannot be found")
	}
	if err != nil {
		return s.fail(ctx, r, err)
	}
	m.Ref = ref
	details, err := s.catalog.Merged(ctx, &m)
	if err != nil {
		return s.fail(ctx, r, err)
	}
	var seasons []int
	latest := 0
	for _, season := range details.Seasons {
		if season.Season > 0 {
			seasons = append(seasons, season.Season)
			if season.Aired > 0 {
				latest = max(latest, season.Season)
			}
		}
	}
	if r.Scope == ScopeLatest && latest > 0 {
		seasons = []int{latest}
	}
	if len(seasons) == 0 {
		return s.fail(ctx, r, errors.New("the series is already there and lists no seasons"))
	}
	r, err = s.store.Update(ctx, r.ID, []string{Adding}, func(r *store.Request) (store.Change, error) {
		r.Operation, r.Scope, r.ItemID, r.Step = OpSeasons, SeasonScope(seasons), ref.ID, ""
		return store.Change{}, nil
	})
	if err != nil {
		return r, err
	}
	return s.fetchSeasons(ctx, r)
}

// The steps of fetching a season, as saved on the request.
const (
	stepMonitored = "monitored"
	stepSearched  = "searched"
)

// seasonDone reports how far a saved step got with a season.
func seasonDone(step string, season int) (monitored, searched bool) {
	what, number, _ := strings.Cut(step, ":")
	at, err := strconv.Atoi(number)
	switch {
	case err != nil || season > at:
		return false, false
	case season < at:
		return true, true
	}
	return true, what == stepSearched
}

// fetchSeasons monitors and searches each wanted season, saving every step so
// that a retry carries on where it stopped. Nothing is ever undone.
func (s *Service) fetchSeasons(ctx context.Context, r store.Request) (store.Request, error) {
	ref := arr.Ref{Service: r.Service, ID: r.ItemID}
	seasons := SeasonsOf(r)
	if len(seasons) == 0 {
		return s.fail(ctx, r, errors.New("no season to fetch"))
	}
	save := func(step string, season int) error {
		updated, err := s.store.Update(ctx, r.ID, []string{Adding}, func(r *store.Request) (store.Change, error) {
			r.Step = fmt.Sprintf("%s:%d", step, season)
			return store.Change{}, nil
		})
		if err == nil {
			r = updated
		}
		return err
	}
	for _, season := range seasons {
		monitored, searched := seasonDone(r.Step, season)
		if !monitored {
			if _, err := s.catalog.Arr.MonitorSeason(ctx, ref, season); err != nil {
				return s.fail(ctx, r, partial(r, season, "not monitored, not searched", err))
			}
			if err := save(stepMonitored, season); err != nil {
				return r, err
			}
		}
		if !searched {
			if _, err := s.catalog.Arr.TriggerSearch(ctx, ref, season); err != nil {
				return s.fail(ctx, r, partial(r, season, "monitored, but the search was not started", err))
			}
			if err := save(stepSearched, season); err != nil {
				return r, err
			}
		}
	}
	return s.added(ctx, r, r.ItemID)
}

// partial says exactly what was and was not done.
func partial(r store.Request, season int, what string, cause error) error {
	var done []string
	for _, n := range SeasonsOf(r) {
		if _, searched := seasonDone(r.Step, n); searched {
			done = append(done, strconv.Itoa(n))
		}
	}
	text := fmt.Sprintf("season %d: %s (%s)", season, what, cause.Error())
	if len(done) > 0 {
		text = "seasons " + strings.Join(done, ", ") + " are done; " + text
	}
	return &partialError{text, cause}
}

type partialError struct {
	text  string
	cause error
}

func (e *partialError) Error() string { return e.text }
func (e *partialError) Unwrap() error { return e.cause }
