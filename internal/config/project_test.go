package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestProjectResolution(t *testing.T) {
	type fields = map[string]any
	raw := fields{
		"schema_version": int64(1), "default_design": "Core",
		"defaults": fields{"synth_flags": []any{"first"}, "sim_flags": []any{"base"}, "act_configs": []any{"b.conf", "/opt/a.conf"}, "prs_refine": int64(4)},
		"designs": fields{
			"Core": fields{"profiles": []any{"default", "split"}, "default_profile": "split", "flow": "dataflow", "synth_flags": []any{"second"}, "sim_timeout": "4s"},
			"raw":  fields{"flow": "prs", "top": "ns::Raw<8>", "prs_refine": int64(0)},
		},
		"profiles": fields{"split": fields{"synth_mode": "decomp", "synth_flags": []any{}, "sim_flags": []any{"-v", "a b", ""}, "sim_timeout": "5s", "prs_refine": int64(2)}},
		"tests":    fields{"cpu/check": fields{"source": "tests/cpu/check.act", "design": "Core", "profile": "split", "sim_flags": []any{}, "sim_timeout": "0"}},
	}
	p, err := parseProject("/work", raw)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.Select("", "")
	if err != nil || v.DesignName != "Core" || v.ProfileName != "split" || v.PRSTop != "ring_decomp_main" || *v.PRSRefine != 2 || v.SynthFlags == nil || len(v.SynthFlags) != 0 || !reflect.DeepEqual(v.ActConfigs, []string{"/work/b.conf", "/opt/a.conf"}) || !reflect.DeepEqual(v.SimFlags, []string{"-v", "a b", ""}) || v.SimTimeout != "5s" {
		t.Fatalf("%+v %v", v, err)
	}
	v, err = p.ForTest("cpu/check", "")
	if err != nil || v.SimFlags == nil || len(v.SimFlags) != 0 || v.SimTimeout != "0" {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err = p.ForTest("cpu/check", "default"); err == nil {
		t.Fatal("expected profile conflict")
	}
	v, err = p.Select("Core", "default")
	if err != nil || v.PRSTop != "ring_main" || *v.PRSRefine != 4 || v.SimTimeout != "4s" || !reflect.DeepEqual(v.SynthFlags, []string{"second"}) {
		t.Fatalf("%+v %v", v, err)
	}
	v, err = p.Select("raw", "")
	if err != nil || v.PRSTop != "ns::Raw<8>" || *v.PRSRefine != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	for _, pair := range [][2]string{{"raw", "split"}, {"core", ""}, {"Core", "bad"}} {
		if _, err = p.Select(pair[0], pair[1]); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
}

func TestProjectCandidates(t *testing.T) {
	type fields = map[string]any
	p, err := parseProject("/work", fields{"schema_version": int64(1)})
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.Select("", "")
	if err != nil || v.Source != "/work/src/main.act" || v.DesignName != "main" || v.ProfileName != "default" || v.Top != "main" || v.Flow != "chp" || v.Channel != "bd" || *v.PRSRefine != 1 || v.SimTimeout != "30s" || len(p.Discovery) != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	p, err = parseProject("/work", fields{"schema_version": int64(1), "designs": fields{"A": fields{}, "B": fields{"profiles": []any{"default", "p"}}}, "profiles": fields{"p": fields{}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "B"} {
		if _, err = p.Select(name, ""); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("expected ambiguity: %v", err)
		}
	}
	if len(p.Discovery) != 0 {
		t.Fatal(p.Discovery)
	}
}

func TestInvalidProject(t *testing.T) {
	type fields = map[string]any
	for _, tc := range []struct {
		key   string
		value any
		want  string
	}{
		{"schema_version", int64(2), "schema_version"}, {"schema_version", "1", "schema_version"},
		{"default_design", "missing", "default_design"}, {"Designs", fields{}, "Designs"},
		{"designs", fields{}, "designs"}, {"designs", fields{"A": fields{"Top": "foo"}}, "Top"},
		{"designs", fields{"A": fields{"profiles": []any{}}}, "profiles"},
		{"designs", fields{"A": fields{"top": "ns::X"}}, "prs_top"},
		{"designs", fields{"A": fields{"prs_test": "missing"}}, "prs_test"},
		{"profiles", fields{"default": fields{}}, "default"}, {"profiles", fields{"p": fields{"flow": "chp"}}, "flow"},
		{"profiles", fields{"bad/name": fields{}}, "bad/name"},
		{"defaults", fields{"act_flags": []any{"-cnf=x"}}, "act_flags"},
		{"defaults", fields{"config_deps": []any{"bad path"}}, "config_deps"},
		{"defaults", fields{"prs_refine": int64(-1)}, "prs_refine"},
		{"tests", fields{"../t": fields{}}, "ID"},
		{"tests", fields{"t": fields{"source": "t.act", "dut": "ptype"}}, "dut"},
		{"tests", fields{"t": fields{"source": "t.act", "profile": "bad"}}, "profile"},
		{"discovery", []any{fields{"root": "../other"}}, "root"},
	} {
		_, err := parseProject("/work", fields{"schema_version": int64(1), tc.key: tc.value})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %s, got %v", tc.key, tc.want, err)
		}
	}
}
