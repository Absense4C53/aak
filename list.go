package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/Absense4C53/aak/internal/config"
)

// Keep the public inventory independent of the configuration and run records.
type listItem struct {
	Name         string    `json:"name,omitempty"`
	Flow         string    `json:"flow,omitempty"`
	ID           string    `json:"id,omitempty"`
	Design       string    `json:"design,omitempty"`
	Model        string    `json:"model,omitempty"`
	FixedProfile string    `json:"fixed_profile,omitempty"`
	Designs      *[]string `json:"designs,omitempty"`
}

func inventory(p *config.Project, kind, design string) []listItem {
	items := []listItem{}
	switch kind {
	case "designs":
		for name, d := range p.Designs {
			if design == "" || name == design {
				items = append(items, listItem{Name: name, Flow: d.Flow})
			}
		}
	case "profiles":
		enabled := make(map[string][]string)
		for name, d := range p.Designs {
			if design == "" || name == design {
				for _, profile := range d.Profiles {
					enabled[profile] = append(enabled[profile], name)
				}
			}
		}
		for name := range p.Profiles {
			designs := enabled[name]
			if designs == nil {
				if design != "" {
					continue
				}
				designs = []string{}
			}
			sort.Strings(designs)
			items = append(items, listItem{Name: name, Designs: &designs})
		}
	case "tests":
		for id, t := range p.Tests {
			if design == "" || design == t.Design {
				items = append(items, listItem{ID: id, Design: t.Design, Model: t.Model, FixedProfile: t.Profile})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if kind == "tests" {
			return items[i].ID < items[j].ID
		}
		return items[i].Name < items[j].Name
	})
	return items
}

func listObjects(root, kind, design string, asJSON bool, stdout, stderr io.Writer) int {
	p, err := config.Load(root)
	if err != nil {
		fmt.Fprintf(stderr, "aak: %v\n", err)
		return 2
	}
	if _, ok := p.Designs[design]; design != "" && !ok {
		fmt.Fprintf(stderr, "aak: aak.toml: unknown design %q\n", design)
		return 2
	}
	items := inventory(p, kind, design)
	if asJSON {
		err = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, kind: items})
	} else {
		for _, item := range items {
			switch kind {
			case "designs":
				_, err = fmt.Fprintf(stdout, "%s\t%s\n", item.Name, item.Flow)
			case "profiles":
				_, err = fmt.Fprintln(stdout, item.Name)
			case "tests":
				if item.FixedProfile == "" {
					item.FixedProfile = "-"
				}
				_, err = fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", item.ID, item.Design, item.Model, item.FixedProfile)
			}
			if err != nil {
				break
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "aak: write list: %v\n", err)
		return 1
	}
	return 0
}
