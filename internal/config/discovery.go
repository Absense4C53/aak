package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WalkDir skips links below the root. Check every component leading to
// the root as well, including intermediate directories in nested rules.
func (p *Project) discoveryRoot(root string, implicit bool) (bool, error) {
	rel, err := filepath.Rel(p.Root, root)
	if err != nil {
		return false, err
	}
	dir := p.Root
	for _, part := range strings.Split(rel, "/") {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if implicit {
				return false, nil
			}
			return false, fmt.Errorf("symbolic link in discovery root %q", dir)
		}
		if !info.IsDir() {
			return false, fmt.Errorf("%q is not a directory", dir)
		}
	}
	return true, nil
}

func (p *Project) discover(implicit bool) error {
	type entry struct{ design, source string }
	explicit := make(map[entry]bool)
	for _, t := range p.Tests {
		explicit[entry{t.Design, t.Source}] = true
	}
	seen := make(map[string]int)
	for i, rule := range p.Discovery {
		ok, err := p.discoveryRoot(rule.Root, implicit)
		if err != nil {
			return fmt.Errorf("discovery[%d].root: %w", i, err)
		}
		if !ok {
			continue
		}
		err = filepath.WalkDir(rule.Root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != rule.Root && !rule.Recursive {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), "_test.act") {
				return nil
			}
			if explicit[entry{rule.Design, path}] {
				return nil
			}
			if prev, found := seen[path]; found {
				return fmt.Errorf("duplicate discovery of %q with discovery[%d]", path, prev)
			}
			seen[path] = i
			rel, err := filepath.Rel(p.Root, path)
			if err != nil {
				return err
			}
			id := strings.TrimSuffix(strings.TrimPrefix(rel, "tests/"), ".act")
			if !validID(id) {
				return fmt.Errorf("invalid ID %q from %q", id, rel)
			}
			if other, exists := p.Tests[id]; exists {
				return fmt.Errorf("duplicate test ID %q for %q and %q", id, other.Source, path)
			}
			return p.register(id, rule.Design, table{fields: map[string]any{"source": path}})
		})
		if err != nil {
			return fmt.Errorf("discovery[%d] (%s): %w", i, rule.Root, err)
		}
	}
	return nil
}
