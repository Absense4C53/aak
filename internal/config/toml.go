package config

import (
	"fmt"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Load reads aak.toml and indexes test filenames without opening sources or inputs.
func Load(dir string) (*Project, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	if !makePath.MatchString(root) {
		return nil, fmt.Errorf("unsupported project path %q", root)
	}
	path := filepath.Join(root, "aak.toml")
	// Decoding to a map avoids case-insensitive struct matching and preserves
	// the distinction between absent keys and explicitly empty tables/lists.
	var raw map[string]any
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p, err := parseProject(root, raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}
