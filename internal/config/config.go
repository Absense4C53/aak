package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Consume each known key once. Check leftover keys even for empty tables.
type table struct {
	fields map[string]any
	err    error
}

func (t *table) fail(key, reason string) {
	if t.err == nil {
		t.err = fmt.Errorf("%s: %s", key, reason)
	}
}

func (t *table) take(key string) any {
	v := t.fields[key]
	delete(t.fields, key)
	return v
}

func (t *table) finish() error {
	if t.err == nil && len(t.fields) > 0 {
		t.fail(names(t.fields)[0], "unknown or inapplicable field")
	}
	return t.err
}

func (t *table) str(key, fallback string) string {
	v := t.take(key)
	if v == nil {
		return fallback
	}
	s, ok := v.(string)
	if !ok || s == "" || strings.ContainsRune(s, 0) {
		t.fail(key, "expected non-empty string without NUL")
	}
	return s
}

func (t *table) enum(key, fallback string, values ...string) string {
	s := t.str(key, fallback)
	if s == "" {
		return s
	}
	for _, v := range values {
		if s == v {
			return s
		}
	}
	t.fail(key, "expected "+strings.Join(values, " or "))
	return s
}

func (t *table) list(key string) []string {
	v := t.take(key)
	if v == nil {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		t.fail(key, "expected string array")
		return nil
	}
	out := make([]string, len(a))
	for i, item := range a {
		s, ok := item.(string)
		if !ok || strings.ContainsRune(s, 0) {
			t.fail(fmt.Sprintf("%s[%d]", key, i), "expected string without NUL")
		}
		out[i] = s
	}
	return out
}

func (t *table) object(key string) map[string]any {
	v := t.take(key)
	if v == nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.fail(key, "expected table")
	}
	return m
}

func (t *table) rows(key string) []map[string]any {
	v := t.take(key)
	if v == nil {
		return nil
	}
	switch a := v.(type) {
	case []map[string]any:
		return a
	case []any:
		out := make([]map[string]any, len(a))
		for i, item := range a {
			m, ok := item.(map[string]any)
			if !ok {
				t.fail(fmt.Sprintf("%s[%d]", key, i), "expected table")
			}
			out[i] = m
		}
		return out
	default:
		t.fail(key, "expected array of tables")
		return nil
	}
}

func (t *table) path(root, key, s string) string {
	if s == "" || strings.ContainsRune(s, 0) {
		t.fail(key, "invalid path")
		return ""
	}
	if !filepath.IsAbs(s) {
		s = root + "/" + s
	}
	if !makePath.MatchString(s) {
		t.fail(key, "unsupported Make or ACT path "+s)
	}
	return filepath.Clean(s)
}

func (t *table) flags(key string) []string {
	a := t.list(key)
	for _, s := range a {
		if s == "-cnf" || strings.HasPrefix(s, "-cnf=") {
			t.fail(key, "use act_configs instead of -cnf")
		}
	}
	return a
}

var (
	// Match the M1 Make/ACT path restrictions.
	makePath     = regexp.MustCompile(`^/[A-Za-z0-9_./+@~-]*$`)
	plainProcess = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	processName  = regexp.MustCompile(`^(::)?[A-Za-z_][A-Za-z0-9_]*(::[A-Za-z_][A-Za-z0-9_]*)*(<[A-Za-z0-9_:@,+<> -]*>)?$`)
	timeoutValue = regexp.MustCompile(`^([0-9]+(\.[0-9]*)?|\.[0-9]+)[smhd]?$`)
	techName     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]*$`)
)

func (t *table) process(key, fallback string) string {
	s := t.str(key, fallback)
	if s == "" {
		return ""
	}
	depth := 0
	for _, c := range s {
		if c == '<' {
			depth++
		}
		if c == '>' {
			depth--
			if depth < 0 {
				break
			}
		}
	}
	if !processName.MatchString(s) || depth != 0 {
		t.fail(key, "invalid ACT process name "+s)
	}
	return s
}

func (t *table) simulation() Simulation {
	s := Simulation{SimFlags: t.flags("sim_flags"), SimTimeout: t.str("sim_timeout", "")}
	if s.SimTimeout != "" && !timeoutValue.MatchString(s.SimTimeout) {
		t.fail("sim_timeout", "invalid timeout duration")
	}
	return s
}

func (t *table) options(root string) Options {
	v := Options{
		SynthMode: t.enum("synth_mode", "", "ring", "decomp"), Channel: t.str("channel", ""),
		PRSTop: t.process("prs_top", ""), DecompTop: t.process("decomp_top", ""),
		NetlistTech: t.str("netlist_tech", ""),
		ActFlags:    t.flags("act_flags"), DflowFlags: t.flags("dflow_flags"),
		DecompFlags: t.flags("decomp_flags"), SynthFlags: t.flags("synth_flags"), NetlistFlags: t.flags("netlist_flags"),
		ActConfigs: t.list("act_configs"), ConfigDeps: t.list("config_deps"), Simulation: t.simulation(),
	}
	if n := t.take("prs_refine"); n != nil {
		i, ok := n.(int64)
		if !ok || i < 0 {
			t.fail("prs_refine", "expected non-negative integer")
		}
		v.PRSRefine = &i
	}
	if v.Channel != "" && !segment.MatchString(v.Channel) {
		t.fail("channel", "invalid channel name")
	}
	if filepath.IsAbs(v.NetlistTech) {
		v.NetlistTech = t.path(root, "netlist_tech", v.NetlistTech)
	} else if v.NetlistTech != "" && !techName.MatchString(v.NetlistTech) {
		t.fail("netlist_tech", "expected technology name or absolute path")
	}
	for i, s := range v.ActConfigs {
		v.ActConfigs[i] = t.path(root, "act_configs", s)
	}
	for i, s := range v.ConfigDeps {
		v.ConfigDeps[i] = t.path(root, "config_deps", s)
	}
	return v
}

func parseProject(root string, raw map[string]any) (*Project, error) {
	t := table{fields: raw}
	if t.take("schema_version") != int64(1) {
		return nil, fmt.Errorf("schema_version: expected integer 1")
	}
	p := &Project{
		Root: root, DefaultDesign: t.str("default_design", ""),
		Designs: map[string]Design{}, Profiles: map[string]Profile{"default": {}},
		Tests: map[string]Test{},
	}
	defaults := table{fields: t.object("defaults")}
	designs := table{fields: t.object("designs")}
	profiles := table{fields: t.object("profiles")}
	tests := table{fields: t.object("tests")}
	discovery := t.rows("discovery")
	if err := t.finish(); err != nil {
		return nil, err
	}
	p.Defaults = defaults.options(root)
	if err := defaults.finish(); err != nil {
		return nil, fmt.Errorf("defaults: %w", err)
	}
	for _, name := range names(profiles.fields) {
		if name == "default" || !segment.MatchString(name) {
			return nil, fmt.Errorf("profiles.%s: invalid or reserved name", name)
		}
		r := table{fields: profiles.object(name)}
		p.Profiles[name] = Profile{r.options(root)}
		if err := r.finish(); err != nil {
			return nil, fmt.Errorf("profiles.%s: %w", name, err)
		}
	}
	if profiles.err != nil {
		return nil, fmt.Errorf("profiles: %w", profiles.err)
	}
	if designs.fields == nil {
		designs.fields = map[string]any{"main": map[string]any{}}
	}
	if len(designs.fields) == 0 {
		return nil, fmt.Errorf("designs: expected at least one design")
	}
	for _, name := range names(designs.fields) {
		if !segment.MatchString(name) {
			return nil, fmt.Errorf("designs.%s: invalid name", name)
		}
		r := table{fields: designs.object(name)}
		d := Design{
			Source: r.path(root, "source", r.str("source", "src/main.act")),
			Top:    r.process("top", "main"), Flow: r.enum("flow", "chp", "chp", "dataflow", "prs"),
			Profiles: r.list("profiles"), DefaultProfile: r.str("default_profile", ""),
			SimTest: r.str("sim_test", ""), PRSTest: r.str("prs_test", ""), Options: r.options(root),
		}
		if d.Profiles == nil {
			d.Profiles = []string{"default"}
		}
		if len(d.Profiles) == 0 {
			r.fail("profiles", "no enabled profiles")
		}
		seen := map[string]bool{}
		for _, n := range d.Profiles {
			if _, ok := p.Profiles[n]; !ok || seen[n] {
				r.fail("profiles", "unknown or duplicate profile "+n)
			}
			seen[n] = true
		}
		if d.DefaultProfile != "" && !seen[d.DefaultProfile] {
			r.fail("default_profile", "disabled profile "+d.DefaultProfile)
		}
		if err := r.finish(); err != nil {
			return nil, fmt.Errorf("designs.%s: %w", name, err)
		}
		p.Designs[name] = d
		for _, n := range d.Profiles {
			if _, err := p.resolve(name, n); err != nil {
				return nil, fmt.Errorf("designs.%s (profile %s): %w", name, n, err)
			}
		}
	}
	if designs.err != nil {
		return nil, fmt.Errorf("designs: %w", designs.err)
	}
	if _, ok := p.Designs[p.DefaultDesign]; p.DefaultDesign != "" && !ok {
		return nil, fmt.Errorf("default_design: unknown design %q", p.DefaultDesign)
	}
	if err := p.registrations(tests, discovery); err != nil {
		return nil, err
	}
	return p, nil
}
