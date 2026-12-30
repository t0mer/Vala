package request

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/t0mer/vala/internal/arr"
)

// Target is where and how a title will be added.
type Target struct {
	// Labels are the configured labels that exist as tags in the service.
	Labels []string
	// Missing are the configured labels without a tag; they are disabled.
	Missing []string
	Profile string
	Root    string
	// FreeBytes is the free space of the root folder, if reported.
	FreeBytes *int64
	// Problems say what stops a title from being added.
	Problems []string
}

func (s *Service) labelsFor(kind string) []string {
	if kind == arr.Series {
		return s.cfg.LabelsShows
	}
	return s.cfg.LabelsMovies
}

func (s *Service) options(ctx context.Context, service string) (arr.Instance, error) {
	res, err := s.catalog.Arr.Options(ctx, service)
	if err != nil {
		return arr.Instance{}, err
	}
	if Degraded(res.Degraded, service) {
		return arr.Instance{}, ErrDegraded
	}
	for _, item := range res.Items {
		if item.Instance == service {
			return item, nil
		}
	}
	return arr.Instance{}, fmt.Errorf("arr-mcp has no service called %s", service)
}

// Target works out the labels, quality profile and root folder for a kind and
// the chosen label, which may be empty.
func (s *Service) Target(ctx context.Context, kind, label string) (Target, error) {
	inst, err := s.options(ctx, ServiceFor(kind))
	if err != nil {
		return Target{}, err
	}
	return s.target(kind, label, inst), nil
}

func (s *Service) target(kind, label string, inst arr.Instance) Target {
	var t Target
	for _, l := range s.labelsFor(kind) {
		if slices.ContainsFunc(inst.Tags, func(tag string) bool { return strings.EqualFold(tag, l) }) {
			t.Labels = append(t.Labels, l)
		} else {
			t.Missing = append(t.Missing, l)
		}
	}

	profile, root, suffix := s.cfg.QualityProfileMovies, s.cfg.RootFolderMovies, "MOVIES"
	if kind == arr.Series {
		profile, root, suffix = s.cfg.QualityProfileShows, s.cfg.RootFolderShows, "SHOWS"
	}

	names := make([]string, len(inst.QualityProfiles))
	for i, p := range inst.QualityProfiles {
		names[i] = p.Name
		if strings.EqualFold(p.Name, profile) || strconv.Itoa(p.ID) == profile {
			t.Profile = p.Name
		}
	}
	switch {
	case profile == "" && len(names) == 1:
		t.Profile = names[0]
	case profile == "":
		t.Problems = append(t.Problems, fmt.Sprintf("set QUALITY_PROFILE_%s to one of: %s", suffix, strings.Join(names, ", ")))
	case t.Profile == "":
		t.Problems = append(t.Problems, fmt.Sprintf("QUALITY_PROFILE_%s: no profile %q; there are: %s", suffix, profile, strings.Join(names, ", ")))
	}

	want, variable := root, "ROOT_FOLDER_"+suffix
	if own := s.cfg.LabelRootFolders[label]; own != "" {
		want, variable = own, "LABEL_ROOT_FOLDERS"
	}
	paths := make([]string, len(inst.RootFolders))
	for i, f := range inst.RootFolders {
		paths[i] = f.Path
		if samePath(f.Path, want) || (want == "" && len(inst.RootFolders) == 1) {
			t.Root, t.FreeBytes = f.Path, f.FreeBytes
		}
	}
	if t.Root == "" {
		switch {
		case want != "":
			t.Problems = append(t.Problems, fmt.Sprintf("%s: no root folder %q; there are: %s", variable, want, strings.Join(paths, ", ")))
		case !s.everyLabelHasRoot(kind):
			t.Problems = append(t.Problems, fmt.Sprintf("set %s to one of: %s", variable, strings.Join(paths, ", ")))
		}
	}
	return t
}

func (s *Service) everyLabelHasRoot(kind string) bool {
	return !slices.ContainsFunc(s.labelsFor(kind), func(l string) bool { return s.cfg.LabelRootFolders[l] == "" })
}

func samePath(a, b string) bool {
	trim := func(p string) string {
		if len(p) > 1 {
			p = strings.TrimRight(p, `/\`)
		}
		return p
	}
	return b != "" && strings.EqualFold(trim(a), trim(b))
}

// Verify checks every configured label, profile and root folder, and returns
// what is wrong.
func (s *Service) Verify(ctx context.Context) ([]string, error) {
	var problems []string
	for _, kind := range []string{arr.Movie, arr.Series} {
		labels := s.labelsFor(kind)
		if len(labels) == 0 {
			continue
		}
		inst, err := s.options(ctx, ServiceFor(kind))
		if err != nil {
			return problems, err
		}
		for i, label := range labels {
			t := s.target(kind, label, inst)
			if i == 0 {
				for _, missing := range t.Missing {
					problems = append(problems, fmt.Sprintf("%s has no tag %q, so that label is disabled", ServiceFor(kind), missing))
				}
			}
			for _, p := range t.Problems {
				if !slices.Contains(problems, p) {
					problems = append(problems, p)
				}
			}
		}
	}
	return problems, nil
}
