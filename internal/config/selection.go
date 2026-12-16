package config

import (
	"fmt"
	"sort"
	"strings"
)

// TestSelection describes test (ID, design set or All) or a single
// simulation (Model "chp" or "prs"). Empty selectors use project defaults.
type TestSelection struct {
	ID, Design, Profile, Model string
	All                        bool
}

type SelectedTest struct {
	ID            string
	Test          Test
	Configuration Configuration
}

// SelectTests resolves the entire set before a caller starts any work.
func (p *Project) SelectTests(q TestSelection) ([]SelectedTest, error) {
	ids, err := p.testIDs(q)
	if err != nil {
		return nil, fmt.Errorf("aak.toml: %w", err)
	}
	out := make([]SelectedTest, 0, len(ids))
	for _, id := range ids {
		cfg, err := p.ForTest(id, q.Profile)
		if err != nil {
			return nil, err
		}
		out = append(out, SelectedTest{id, p.Tests[id], cfg})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Test.Design != b.Test.Design {
			return a.Test.Design < b.Test.Design
		}
		if a.Configuration.ProfileName != b.Configuration.ProfileName {
			return a.Configuration.ProfileName < b.Configuration.ProfileName
		}
		return a.ID < b.ID
	})
	return out, nil
}

func (p *Project) testIDs(q TestSelection) ([]string, error) {
	if q.All && (q.Profile != "" || q.ID != "" || q.Design != "" || q.Model != "") {
		return nil, fmt.Errorf("--all conflicts with a test ID, --design, --profile or simulation")
	}
	if q.ID != "" {
		if q.Model != "" {
			return nil, fmt.Errorf("simulation does not accept a test ID")
		}
		t, ok := p.Tests[q.ID]
		if !ok {
			return nil, fmt.Errorf("unknown test %q", q.ID)
		}
		if q.Design != "" && q.Design != t.Design {
			return nil, fmt.Errorf("test %q belongs to design %q, conflicts with %q", q.ID, t.Design, q.Design)
		}
		return []string{q.ID}, nil
	}
	if !q.All {
		name, err := selectName("design", q.Design, p.DefaultDesign, names(p.Designs))
		if err != nil {
			return nil, err
		}
		q.Design = name
		d := p.Designs[name]
		var id string
		switch q.Model {
		case "chp":
			id = d.SimTest
		case "prs":
			id = d.PRSTest
		case "":
		default:
			return nil, fmt.Errorf("unknown simulation model %q", q.Model)
		}
		if id != "" {
			return []string{id}, nil
		}
		if q.Profile != "" {
			if _, err := selectName("profile", q.Profile, "", d.Profiles); err != nil {
				return nil, fmt.Errorf("designs.%s: %w", name, err)
			}
		}
	}
	var ids []string
	for _, id := range names(p.Tests) {
		t := p.Tests[id]
		if q.Design != "" && t.Design != q.Design || q.Model != "" && t.Model != q.Model {
			continue
		}
		if q.Profile != "" && t.Profile != "" && t.Profile != q.Profile {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no matching tests (design=%q profile=%q model=%q)", q.Design, q.Profile, q.Model)
	}
	if q.Model != "" && len(ids) > 1 {
		return nil, fmt.Errorf("designs.%s: ambiguous %s test (%s)", q.Design, q.Model, strings.Join(ids, ", "))
	}
	return ids, nil
}
