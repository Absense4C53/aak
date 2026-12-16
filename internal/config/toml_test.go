package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readConfig(t *testing.T, data string) (*Project, error) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "aak.toml"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(root)
}

func TestLoadProject(t *testing.T) {
	p, err := readConfig(t, "schema_version = 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Select("main", "default"); err != nil {
		t.Fatal(err)
	}
	p, err = readConfig(t, `
schema_version = 1
[defaults]
act_configs = ["one.conf", "two.conf"]
sim_flags = ["old"]
[designs.cpu]
top = "lib::CPU<8>"
profiles = ["fast","slow"]
prs_test = "bus/read"
[profiles.fast]
prs_top = "generated"
act_configs = []
sim_flags = ["-v", "two words"]
[profiles.slow]
synth_mode = "decomp"
decomp_top = "lowered"
[tests."bus/read"]
profile = "fast"
source = "tests/bus/read_prs_test.act"
dut = "ptype"
sim = "tests/bus/read.sim"
sim_flags = []
[[tests."bus/read".inputs]]
source = "/external/not generated"
target = "work/_infile_.0"
[[discovery]]
root = "tests/bus"
recursive = true
`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.ForTest("bus/read", "")
	if err != nil || v.ProfileName != "fast" || len(v.SimFlags) != 0 || len(v.ActConfigs) != 0 || v.PRSTop != "generated" {
		t.Fatalf("%+v %v", v, err)
	}
	test := p.Tests["bus/read"]
	if test.Top != "read_prs_test" || test.Design != "cpu" || test.Model != "prs" || test.DUT != "ptype" || len(test.Inputs) != 1 || !p.Discovery[0].Recursive {
		t.Fatal(test)
	}
	slow, err := p.Select("", "slow")
	if err != nil || slow.PRSTop != "ring_lowered" || *slow.PRSRefine != 2 || len(slow.ActConfigs) != 2 {
		t.Fatalf("%+v %v", slow, err)
	}
}

func TestRejectTOML(t *testing.T) {
	for _, tc := range []struct{ data, field string }{
		{"", "schema_version"}, {"Schema_version=1", "schema_version"}, {"schema_version=1.0", "schema_version"}, {"schema_version=2", "schema_version"},
		{"schema_version=1\nschema_version=1", "schema_version"},
		{"schema_version=1\n[Defaults]", "Defaults"},
		{"schema_version=1\n[designs.abc]\nTOP='bad'", "TOP"},
		{"schema_version=1\n[designs.abc]\nflow='CHP'", "flow"},
		{"schema_version=1\n[designs.abc]\nsource=''", "source"},
		{"schema_version=1\n[designs.abc]\nprofiles=['default','default']", "profiles"},
		{"schema_version=1\n[designs.abc]\ndefault_profile='off'", "default_profile"},
		{"schema_version=1\n[designs.1bad]", "1bad"},
		{"schema_version=1\n[defaults]\nact_configs=['a',2]", "act_configs"},
		{"schema_version=1\n[defaults]\nsynth_flags='-E abc'", "synth_flags"},
		{"schema_version=1\n[defaults]\nprs_refine=true", "prs_refine"},
		{"schema_version=1\n[profiles.p]\nsynth_mode='other'", "synth_mode"},
		{"schema_version=1\n[designs.a]\n[designs.b]\n[tests.t]\nsource='t.act'", "design"},
		{"schema_version=1\n[profiles.p]\n[tests.t]\nsource='t.act'\nprofile='p'", "profile"},
		{"schema_version=1\n[tests.t]\nsource='t.act'\nsynth_flags=[]", "synth_flags"},
		{"schema_version=1\n[tests.t]\nsource='t.act'\nmodel='dataflow'", "model"},
		{"schema_version=1\n[tests.t]\nsource='t.act'\ninputs=[{source='x',target='../escape'}]", "target"},
		{"schema_version=1\n[tests.t]\nsource='t.act'\ninputs=[{source='x',target='a'},{source='y',target='a/b'}]", "target"},
		{"schema_version=1\n[designs.a]\nprs_test='t'\n[tests.t]\nsource='t.act'", "prs_test"},
	} {
		_, err := readConfig(t, tc.data)
		if err == nil || !strings.Contains(err.Error(), "aak.toml") || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%q: expected %s, got %v", tc.data, tc.field, err)
		}
	}
}
