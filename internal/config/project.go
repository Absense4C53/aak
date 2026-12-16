package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Project struct {
	Root, DefaultDesign string
	Defaults            Options
	Designs             map[string]Design
	Profiles            map[string]Profile
	Tests               map[string]Test
	Discovery           []Discovery
}

type Design struct {
	Source, Top, Flow                string
	Profiles                         []string
	DefaultProfile, SimTest, PRSTest string
	Options                          Options
}

type Profile struct{ Options Options }

type Test struct {
	Source, Top, Model, Design, Profile string
	DUT, Sim                            string
	Inputs                              []Input
	Simulation
}

type Input struct{ Source, Target string }
type Discovery struct {
	Root, Design string
	Recursive    bool
}

type Simulation struct {
	SimFlags   []string
	SimTimeout string
}

// Empty strings are invalid for declared scalar options. A nil list or
// refinement means omitted, while [] and 0 are explicit overrides.
type Options struct {
	SynthMode, Channel, DecompTop, PRSTop, NetlistTech          string
	PRSRefine                                                   *int64
	ActConfigs, ConfigDeps                                      []string
	ActFlags, DflowFlags, SynthFlags, DecompFlags, NetlistFlags []string
	Simulation
}

// A resolved combination is independent of how it was selected.
type Configuration struct {
	DesignName, ProfileName string
	Source, Top, Flow       string
	Options
}

func (s *Simulation) overlay(o Simulation) {
	if o.SimFlags != nil {
		s.SimFlags = o.SimFlags
	}
	if o.SimTimeout != "" {
		s.SimTimeout = o.SimTimeout
	}
}

func (v *Options) overlay(o Options) {
	if o.SynthMode != "" {
		v.SynthMode = o.SynthMode
	}
	if o.Channel != "" {
		v.Channel = o.Channel
	}
	if o.DecompTop != "" {
		v.DecompTop = o.DecompTop
	}
	if o.PRSTop != "" {
		v.PRSTop = o.PRSTop
	}
	if o.NetlistTech != "" {
		v.NetlistTech = o.NetlistTech
	}
	if o.PRSRefine != nil {
		v.PRSRefine = o.PRSRefine
	}
	if o.ActConfigs != nil {
		v.ActConfigs = o.ActConfigs
	}
	if o.ConfigDeps != nil {
		v.ConfigDeps = o.ConfigDeps
	}
	if o.ActFlags != nil {
		v.ActFlags = o.ActFlags
	}
	if o.DflowFlags != nil {
		v.DflowFlags = o.DflowFlags
	}
	if o.SynthFlags != nil {
		v.SynthFlags = o.SynthFlags
	}
	if o.DecompFlags != nil {
		v.DecompFlags = o.DecompFlags
	}
	if o.NetlistFlags != nil {
		v.NetlistFlags = o.NetlistFlags
	}
	v.Simulation.overlay(o.Simulation)
}

func (p *Project) resolve(name, profile string) (Configuration, error) {
	d := p.Designs[name]
	v := Options{
		SynthMode: "ring", Channel: "bd",
		SynthFlags: []string{"-E", "abc"}, DecompFlags: []string{"-O"},
		Simulation: Simulation{SimTimeout: "30s"},
	}
	v.overlay(p.Defaults)
	v.overlay(d.Options)
	v.overlay(p.Profiles[profile].Options)
	var refine int64
	if d.Flow == "prs" {
		if v.PRSTop == "" {
			v.PRSTop = d.Top
		}
	} else {
		base := d.Top
		refine = 1
		if v.SynthMode == "decomp" {
			if v.DecompTop == "" {
				if !plainProcess.MatchString(base) {
					return Configuration{}, fmt.Errorf("decomp_top required for %q", base)
				}
				v.DecompTop = "decomp_" + base
			}
			base = v.DecompTop
			refine = 2
		}
		if v.PRSTop == "" {
			if !plainProcess.MatchString(base) {
				return Configuration{}, fmt.Errorf("prs_top required for %q", base)
			}
			v.PRSTop = "ring_" + base
		}
	}
	if v.PRSRefine == nil {
		v.PRSRefine = &refine
	}
	return Configuration{name, profile, d.Source, d.Top, d.Flow, v}, nil
}

func names[T any](objects map[string]T) []string {
	keys := make([]string, 0, len(objects))
	for k := range objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func selectName(kind, requested, fallback string, candidates []string) (string, error) {
	if requested == "" {
		requested = fallback
	}
	if requested == "" {
		if len(candidates) == 1 {
			return candidates[0], nil
		}
		return "", fmt.Errorf("ambiguous %s (choose from %s)", kind, strings.Join(candidates, ", "))
	}
	for _, v := range candidates {
		if v == requested {
			return v, nil
		}
	}
	return "", fmt.Errorf("unknown or disabled %s %q (choose from %s)", kind, requested, strings.Join(candidates, ", "))
}

func (p *Project) Select(design, profile string) (Configuration, error) {
	name, err := selectName("design", design, p.DefaultDesign, names(p.Designs))
	if err != nil {
		return Configuration{}, fmt.Errorf("%s: %w", filepath.Join(p.Root, "aak.toml"), err)
	}
	d := p.Designs[name]
	prof, err := selectName("profile", profile, d.DefaultProfile, d.Profiles)
	if err != nil {
		return Configuration{}, fmt.Errorf("%s: designs.%s: %w", filepath.Join(p.Root, "aak.toml"), name, err)
	}
	return p.resolve(name, prof)
}

func (p *Project) ForTest(id, profile string) (Configuration, error) {
	t, ok := p.Tests[id]
	if !ok {
		return Configuration{}, fmt.Errorf("aak.toml: unknown test %q", id)
	}
	if t.Profile != "" {
		if profile != "" && profile != t.Profile {
			return Configuration{}, fmt.Errorf("aak.toml: tests.%s.profile fixed to %q, conflicts with %q", id, t.Profile, profile)
		}
		profile = t.Profile
	}
	v, err := p.Select(t.Design, profile)
	if err != nil {
		return Configuration{}, fmt.Errorf("tests.%s: %w", id, err)
	}
	v.Simulation.overlay(t.Simulation)
	return v, nil
}

var segment = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_-]*$")

// ValidObjectName checks the single-segment syntax for a Design or Profile.
func ValidObjectName(name string) bool {
	return segment.MatchString(name)
}

func validID(id string) bool {
	for _, part := range strings.Split(id, "/") {
		if !segment.MatchString(part) {
			return false
		}
	}
	return true
}
