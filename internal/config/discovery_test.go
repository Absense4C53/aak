package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func catalogDir(t *testing.T, body string, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range append(files, "aak.toml") {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		var data []byte
		if name == "aak.toml" {
			data = []byte("schema_version=1\n" + body)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func catalog(t *testing.T, body string, files ...string) *Project {
	t.Helper()
	p, err := Load(catalogDir(t, body, files...))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultDiscovery(t *testing.T) {
	p := catalog(t, `[designs.cpu]
sim_test="read_test"
prs_test="bus_prs_test"
[tests."custom/run"]
source="tests/./bad-name_test.act"
top="custom"
inputs=[{source="later",target="_infile_.0"}]`,
		"tests/read_test.act", "tests/bus_prs_test.act", "tests/bad-name_test.act", "tests/sub/read_test.act", "tests/file.act", "tests/a_test.ACT")
	if got := strings.Join(names(p.Tests), ","); got != "bus_prs_test,custom/run,read_test" {
		t.Fatal(got)
	}
	if v := p.Tests["read_test"]; v.Model != "chp" || v.Design != "cpu" || v.Top != "read_test" || v.DUT != "" {
		t.Fatal(v)
	}
	if v := p.Tests["bus_prs_test"]; v.Model != "prs" || v.DUT != "import" || v.Top != "bus_prs_test" {
		t.Fatal(v)
	}
	if v := p.Tests["custom/run"]; v.Top != "custom" || len(v.Inputs) != 1 {
		t.Fatal(v)
	}
	if len(catalog(t, "discovery=[]", "tests/read_test.act").Tests) != 0 {
		t.Fatal("explicit empty discovery ignored")
	}
}

func TestMultiDiscovery(t *testing.T) {
	const designs = "[designs.a]\n[designs.b]\n"
	files := []string{"tests/x_test.act", "tests/a/deep/x_test.act", "other/x_test.act", "other/sub/x_test.act"}
	if len(catalog(t, designs, files...).Tests) != 0 {
		t.Fatal("unexpected automatic discovery")
	}
	p := catalog(t, designs+`[[discovery]]
root="tests/a"
design="a"
recursive=true
[[discovery]]
root="other"
design="b"`, files...)
	if len(p.Tests) != 2 || p.Tests["a/deep/x_test"].Design != "a" || p.Tests["other/x_test"].Design != "b" {
		t.Fatal(p.Tests)
	}
}

func TestDiscoveryErrors(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"[tests.x_test]\nsource='other.act'", "duplicate test ID"},
		{"discovery=[{root='tests',recursive=true},{root='tests/sub'}]", "duplicate discovery"},
		{"discovery=[{root='tests'},{root='.'}]", "duplicate test ID"},
		{"discovery=[{root='../outside'}]", "inside project"},
		{"discovery=[{root='tests/x_test.act'}]", "not a directory"},
		{"discovery=[{root='bad'}]", "invalid ID"},
		{"discovery=[{root='dash'}]", "invalid ACT process"},
		{"[designs.a]\nsim_test='missing_test'", "sim_test"},
		{"[designs.a]\nprs_test='x_test'", "prs_test"},
		{"[designs.a]\nsim_test='x_test'\n[designs.b]\n[[discovery]]\nroot='tests'\ndesign='b'", "sim_test"},
		{"[designs.a]\n[designs.b]\n[[discovery]]\nroot='tests'", "design"},
		{"[profiles.slow]\n[tests.x]\nsource='x.act'\nprofile='slow'", "disabled profile"},
	} {
		root := catalogDir(t, tc.body, "tests/x_test.act", "x_test.act", "tests/sub/y_test.act", "bad/0_test.act", "dash/a-b_test.act")
		if _, err := Load(root); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "aak.toml") {
			t.Errorf("%s: %v (want %s)", tc.body, err, tc.want)
		}
	}
}

func TestDiscoverySymlinks(t *testing.T) {
	outside := catalogDir(t, "", "sub/leak_test.act")
	for _, root := range []string{"tests", "tests/link", "tests/link/sub"} {
		dir := catalogDir(t, "discovery=[{root='"+root+"',recursive=true}]", "tests/good_test.act")
		for name, target := range map[string]string{"link": outside, "link_test.act": filepath.Join(outside, "sub/leak_test.act")} {
			if err := os.Symlink(target, filepath.Join(dir, "tests", name)); err != nil {
				t.Fatal(err)
			}
		}
		p, err := Load(dir)
		if root == "tests" {
			if err != nil || len(p.Tests) != 1 || p.Tests["good_test"].Top != "good_test" {
				t.Fatalf("%+v %v", p, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatal(root, err)
		}
	}
	dir := catalogDir(t, "")
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(dir, "tests")); err != nil {
		t.Fatal(err)
	}
	if p, err := Load(dir); err != nil || len(p.Tests) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
}
