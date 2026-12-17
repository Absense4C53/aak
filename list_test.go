package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestListWithoutTools(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", filepath.Join(root, "no-tools"))
	t.Setenv("ACT_HOME", "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	writeTestFile(t, filepath.Join(root, "aak.toml"), `schema_version=1
[profiles.fast]
[profiles.unused]
[designs.z]
profiles=["fast","default"]
[designs.a]
flow="prs"
[tests."bus/z"]
design="z"
source="z.act"
profile="fast"
inputs=[{source="not-yet-generated.dat",target="_infile_.0"}]
[[discovery]]
root="cases"
design="z"
`, 0600)
	if err := os.Mkdir(filepath.Join(root, "cases"), 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "cases/a_prs_test.act"), "", 0600)
	for _, tc := range []struct{ args, want string }{
		{"list designs", "a\tprs\nz\tchp\n"},
		{"list profiles", "default\nfast\nunused\n"},
		{"list tests", "bus/z\tz\tchp\tfast\ncases/a_prs_test\tz\tprs\t-\n"},
		{"--design a list designs", "a\tprs\n"},
		{"--design a list profiles", "default\n"},
		{"--design a list tests", ""},
		{"--json list designs", `{"version":1,"designs":[{"name":"a","flow":"prs"},{"name":"z","flow":"chp"}]}`},
		{"--json list profiles", `{"version":1,"profiles":[{"name":"default","designs":["a","z"]},{"name":"fast","designs":["z"]},{"name":"unused","designs":[]}]}`},
		{"--json --design z list profiles", `{"version":1,"profiles":[{"name":"default","designs":["z"]},{"name":"fast","designs":["z"]}]}`},
		{"--design z --json list tests", `{"version":1,"tests":[{"id":"bus/z","design":"z","model":"chp","fixed_profile":"fast"},{"id":"cases/a_prs_test","design":"z","model":"prs"}]}`},
		{"--json --design a list tests", `{"version":1,"tests":[]}`},
	} {
		var out, diag bytes.Buffer
		code := run(append([]string{"--project-dir", root}, strings.Fields(tc.args)...), nil, &out, &diag)
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("%s: %d %s", tc.args, code, &diag)
		}
		if strings.Contains(tc.args, "--json") {
			var got, want any
			if json.Unmarshal(out.Bytes(), &got) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: got %s, want %s", tc.args, &out, tc.want)
			}
		} else if out.String() != tc.want {
			t.Errorf("%s: got %q, want %q", tc.args, out.String(), tc.want)
		}
	}
	for _, args := range []string{"--design bad --json list tests", "--profile fast list tests", "list", "list other", "list tests extra", "--json check"} {
		var out, diag bytes.Buffer
		code := run(append([]string{"--project-dir", root}, strings.Fields(args)...), nil, &out, &diag)
		if code != 2 || out.Len() != 0 || diag.Len() == 0 || (strings.Contains(args, "bad") && !strings.Contains(diag.String(), "unknown design")) {
			t.Errorf("%s: %d %q %q", args, code, out.String(), diag.String())
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected files %v %v", entries, err)
	}
	legacy := t.TempDir()
	writeTestFile(t, filepath.Join(legacy, "aak.config.mk"), "", 0600)
	if code, msg := invoke("--project-dir", legacy, "list", "tests"); code != 2 ||
		!strings.Contains(msg, "no longer supported") || !strings.Contains(msg, "Migrating from aak.config.mk") {
		t.Fatal(code, msg)
	}
}
