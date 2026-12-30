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
	// Instance is the arr-mcp id the chosen label belongs to.
	Instance string
	// Labels are the configured labels that exist as tags in the service.
	Labels []string
	// Missing are the configured labels without a tag; they are disabled.
	Missing []string
	// Ambiguous are the labels tagged in more than one instance; they are
	// disabled too.
	Ambiguous []string
	Profile   string
	Root      string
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

// options reads every instance of a service.
func (s *Service) options(ctx context.Context, service string) ([]arr.Instance, error) {
	res, err := s.catalog.Arr.Options(ctx, service)
	if err != nil {
		return nil, err
	}
	if Degraded(res.Degraded, service) {
		return nil, ErrDegraded
	}
	out := slices.DeleteFunc(res.Items, func(i arr.Instance) bool { return arr.TypeOf(i.Instance) != service })
	if len(out) == 0 {
		return nil, fmt.Errorf("arr-mcp has no service called %s", service)
	}
	return out, nil
}

// Target works out the labels for a kind and, for the chosen label, the
// instance, quality profile and root folder. The label may be empty.
func (s *Service) Target(ctx context.Context, kind, label string) (Target, error) {
	instances, err := s.options(ctx, ServiceFor(kind))
	if err != nil {
		return Target{}, err
	}
	return s.target(kind, label, instances), nil
}

// holders are the instances that have the label as a tag.
func holders(instances []arr.Instance, label string) []arr.Instance {
	var out []arr.Instance
	for _, i := range instances {
		if slices.ContainsFunc(i.Tags, func(tag string) bool { return strings.EqualFold(tag, label) }) {
			out = append(out, i)
		}
	}
	return out
}

func names(instances []arr.Instance) string {
	out := make([]string, len(instances))
	for i, inst := range instances {
		out[i] = inst.Instance
	}
	return strings.Join(out, ", ")
}

func (s *Service) target(kind, label string, instances []arr.Instance) Target {
	var t Target
	for _, l := range s.labelsFor(kind) {
		switch len(holders(instances, l)) {
		case 0:
			t.Missing = append(t.Missing, l)
		case 1:
			t.Labels = append(t.Labels, l)
		default:
			t.Ambiguous = append(t.Ambiguous, l)
		}
	}

	// With one instance there is nothing to pick. With several, the label does.
	var inst arr.Instance
	switch held := holders(instances, label); {
	case len(instances) == 1:
		inst = instances[0]
	case label == "":
		return t
	case len(held) == 1:
		inst = held[0]
	default:
		t.Problems = append(t.Problems, fmt.Sprintf("the tag %q must be in exactly one %s instance", label, ServiceFor(kind)))
		return t
	}
	t.Instance = inst.Instance

	profile, root, suffix := s.cfg.QualityProfileMovies, s.cfg.RootFolderMovies, "MOVIES"
	if kind == arr.Series {
		profile, root, suffix = s.cfg.QualityProfileShows, s.cfg.RootFolderShows, "SHOWS"
	}

	profiles := make([]string, len(inst.QualityProfiles))
	for i, p := range inst.QualityProfiles {
		profiles[i] = p.Name
		if strings.EqualFold(p.Name, profile) || strconv.Itoa(p.ID) == profile {
			t.Profile = p.Name
		}
	}
	switch {
	case profile == "" && len(profiles) == 1:
		t.Profile = profiles[0]
	case profile == "":
		t.Problems = append(t.Problems, fmt.Sprintf("set QUALITY_PROFILE_%s to one of: %s", suffix, strings.Join(profiles, ", ")))
	case t.Profile == "":
		t.Problems = append(t.Problems, fmt.Sprintf("QUALITY_PROFILE_%s: no profile %q; there are: %s", suffix, profile, strings.Join(profiles, ", ")))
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
		case len(instances) > 1 && label != "":
			t.Problems = append(t.Problems, fmt.Sprintf("set LABEL_ROOT_FOLDERS for %q to one of: %s", label, strings.Join(paths, ", ")))
		case !s.everyLabelHasRoot(kind):
			t.Problems = append(t.Problems, fmt.Sprintf("set %s to one of: %s", variable, strings.Join(paths, ", ")))
		}
	}
	if len(instances) > 1 {
		for i, p := range t.Problems {
			t.Problems[i] = inst.Instance + ": " + p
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
		service := ServiceFor(kind)
		instances, err := s.options(ctx, service)
		if err != nil {
			return problems, err
		}
		for i, label := range labels {
			t := s.target(kind, label, instances)
			if i == 0 {
				for _, missing := range t.Missing {
					problem := fmt.Sprintf("%s has no tag %q, so that label is disabled", service, missing)
					if len(instances) > 1 {
						problem = fmt.Sprintf("tag %q is in none of %s, so that label is disabled", missing, names(instances))
					}
					problems = append(problems, problem)
				}
				for _, l := range t.Ambiguous {
					problems = append(problems, fmt.Sprintf("the tag %q is in %s; keep it in one, until then that label is disabled", l, names(holders(instances, l))))
				}
			}
			// A label without its one instance is already reported.
			if !slices.Contains(t.Labels, label) && len(instances) > 1 {
				continue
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
