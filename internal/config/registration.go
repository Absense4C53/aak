package config

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

func (p *Project) registrations(tests table, rows []map[string]any) error {
	only := ""
	if len(p.Designs) == 1 {
		only = names(p.Designs)[0]
		if rows == nil {
			p.Discovery = []Discovery{{Root: filepath.Join(p.Root, "tests"), Design: only}}
		}
	}
	for i, row := range rows {
		r := table{fields: row}
		path := r.str("root", "")
		d := Discovery{Root: r.path(p.Root, "root", path), Design: r.str("design", only)}
		rel, err := filepath.Rel(p.Root, d.Root)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			r.fail("root", "must be inside project")
		}
		if _, ok := p.Designs[d.Design]; !ok {
			r.fail("design", "missing or unknown design "+d.Design)
		}
		if v := r.take("recursive"); v != nil {
			b, ok := v.(bool)
			if !ok {
				r.fail("recursive", "expected boolean")
			}
			d.Recursive = b
		}
		if err := r.finish(); err != nil {
			return fmt.Errorf("discovery[%d]: %w", i, err)
		}
		p.Discovery = append(p.Discovery, d)
	}
	for _, id := range names(tests.fields) {
		if !validID(id) {
			return fmt.Errorf("tests.%q: invalid ID", id)
		}
		r := table{fields: tests.object(id)}
		if tests.err != nil {
			return fmt.Errorf("tests: %w", tests.err)
		}
		test := Test{
			Source: r.path(p.Root, "source", r.str("source", "")),
			Design: r.str("design", only), Profile: r.str("profile", ""),
			Simulation: r.simulation(),
		}
		base := filepath.Base(test.Source)
		test.Top = r.process("top", strings.TrimSuffix(base, ".act"))
		model := "chp"
		if strings.HasSuffix(base, "_prs_test.act") {
			model = "prs"
		}
		test.Model = r.enum("model", model, "chp", "prs")
		if test.Model == "prs" {
			test.DUT = r.enum("dut", "import", "import", "ptype")
		}
		if sim := r.str("sim", ""); sim != "" {
			test.Sim = r.path(p.Root, "sim", sim)
		}
		if d, ok := p.Designs[test.Design]; !ok {
			r.fail("design", "missing or unknown design "+test.Design)
		} else if test.Profile != "" {
			if _, err := selectName("profile", test.Profile, "", d.Profiles); err != nil {
				r.fail("profile", err.Error())
			}
		}
		targets := []string{"sim.conf", "aak_dut.act", "top.act", "commands", "sim.log"}
		for i, in := range r.rows("inputs") {
			item := table{fields: in}
			src := item.str("source", "")
			if src == "" {
				item.fail("source", "required")
			}
			if !filepath.IsAbs(src) {
				src = filepath.Join(p.Root, src)
			}
			target := item.str("target", "")
			if !fs.ValidPath(target) || target == "." || strings.Contains(target, "\\") {
				item.fail("target", "expected literal relative file path")
			}
			for _, other := range targets {
				if target == other || strings.HasPrefix(target, other+"/") || strings.HasPrefix(other, target+"/") {
					item.fail("target", "conflicts with "+other)
				}
			}
			if err := item.finish(); err != nil {
				return fmt.Errorf("tests.%s.inputs[%d]: %w", id, i, err)
			}
			targets = append(targets, target)
			test.Inputs = append(test.Inputs, Input{src, target})
		}
		if err := r.finish(); err != nil {
			return fmt.Errorf("tests.%s: %w", id, err)
		}
		p.Tests[id] = test
	}
	for _, name := range names(p.Designs) {
		d := p.Designs[name]
		if err := p.checkDefault(name, "sim_test", d.SimTest, "chp"); err != nil {
			return err
		}
		if err := p.checkDefault(name, "prs_test", d.PRSTest, "prs"); err != nil {
			return err
		}
	}
	return nil
}

func (p *Project) checkDefault(name, key, id, model string) error {
	if id == "" {
		return nil
	}
	if test, ok := p.Tests[id]; ok {
		if test.Design == name && test.Model == model {
			return nil
		}
	} else if validID(id) && strings.HasSuffix(id, "_test") && strings.HasSuffix(id, "_prs_test") == (model == "prs") {
		// Existence of a discovered default can only be checked after discovery.
		for _, rule := range p.Discovery {
			if rule.Design == name {
				return nil
			}
		}
	}
	return fmt.Errorf("designs.%s.%s: invalid %s test reference %q", name, key, model, id)
}
