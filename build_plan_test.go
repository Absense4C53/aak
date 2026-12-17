package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Exercise the embedded GNU Make backend with argv-recording ACT substitutes.
func TestTOMLBuildMockTools(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("GNU Make 4.3+ is required")
	}
	root := t.TempDir()
	project, act := filepath.Join(root, "project"), filepath.Join(root, "act")
	for _, dir := range []string{project, filepath.Join(act, "act"), filepath.Join(act, "bin")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ACT_HOME", act)
	for _, name := range []string{"ACT_PATH", "ACT_STD_CMDLINE", "ACT_TECH", "CAD_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("AAK_TEST_TRACE", root)
	t.Setenv("SOURCE", "unrelated.act")
	t.Setenv("FLOW", "prs")
	t.Setenv("ACT_FLAGS", "-cnf=unrelated.conf")
	t.Setenv("CONFIG_DEPS", "unrelated.stamp")
	t.Setenv("MAKEFLAGS", "--just-print")
	t.Setenv("MAKEFILES", filepath.Join(project, "Makefile"))
	writeTestFile(t, filepath.Join(project, "Makefile"), "$(error unexpected Makefile)\n", 0600)

	tool := `#!/bin/sh
set -eu
name=${0##*/}
if [ "$name" = synth2 ]; then
    mode=ring
    for arg do [ "$arg" != decomp ] || mode=decomp; done
    trace=$name-$mode
else
    trace=$name
fi
printf '%s\000' "$@" > "$AAK_TEST_TRACE/$trace.argv"
case "$name" in
    adepend) for arg do last=$arg; done; printf '%s:\n' "$last";;
    actflat) echo 'prs {';;
    dflowmap) mkdir map; echo mapped > map/entry_chp.act; echo lib > map/entry_chplib.act
              touch map/entry.conf map/entry.stat;;
    synth2) echo design > design.act; echo expressions > expressions.act;;
    prs2net) while [ "$1" != -o ]; do shift; done; echo '.subckt mock' > "$2";;
esac
`
	for _, name := range []string{"adepend", "actflat", "actsim", "dflowmap", "synth2", "prs2net"} {
		writeTestFile(t, filepath.Join(act, "bin", name), tool, 0755)
	}
	args := []string{"", "  spaced  ", "a'\"b", `\#$$(literal)`, `$(shell touch injected)`, "*?;|&", "a\nb\n", "a\r\tb", "tail\\", "雪"}
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	toml := `schema_version = 1
[defaults]
source_unused = true
[designs.pipe]
source = "entry.act"
top = "ns::unit<1, 2>"
flow = "dataflow"
profiles = ["fast"]
[profiles.fast]
synth_mode = "decomp"
channel = "bd"
decomp_top = "decomp_unit"
prs_top = "ring_result"
prs_refine = 3
netlist_tech = "sky130l"
act_configs = ["b.conf", "a.conf"]
config_deps = ["recheck.stamp"]
dflow_flags = ["map flag"]
decomp_flags = ["decomp flag"]
synth_flags = ["ring flag"]
netlist_flags = ["net flag"]
act_flags = ` + string(encoded) + "\n"
	for _, name := range []string{"entry.act", "a.conf", "b.conf", "recheck.stamp"} {
		writeTestFile(t, filepath.Join(project, name), "", 0600)
	}
	call := func(command ...string) (int, string) {
		return invoke(append([]string{"--project-dir", project}, command...)...)
	}
	wantStatus := func(status int, phrase string, command ...string) string {
		t.Helper()
		got, output := call(command...)
		if got != status || !strings.Contains(output, phrase) {
			t.Fatalf("%v: exit %d, want %d and %q in output:\n%s", command, got, status, phrase, output)
		}
		return output
	}
	tomlPath := filepath.Join(project, "aak.toml")
	writeTestFile(t, tomlPath, toml, 0600)
	wantStatus(2, "source_unused", "check")
	toml = strings.Replace(toml, "source_unused = true\n", "", 1)
	writeTestFile(t, tomlPath, toml, 0600)
	for _, command := range [][]string{{"sim"}, {"sim-prs"}, {"test", "--all"}} {
		wantStatus(2, "no matching tests", command...)
	}
	wantStatus(2, "unknown test", "test", "nested/test")
	wantStatus(1, "template file already exists", "init")
	legacy := filepath.Join(project, "aak.config.mk")
	writeTestFile(t, legacy, "$(error unexpected legacy config)\n", 0600)
	wantStatus(2, "no longer supported", "doctor")
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	wantStatus(2, "unknown or disabled profile", "--profile", "default", "doctor")
	t.Setenv("ACT_STD_CMDLINE", "-Vconfig -cnf=other.conf")
	wantStatus(2, "remove -cnf from ACT_STD_CMDLINE", "check")
	t.Setenv("ACT_STD_CMDLINE", "")
	for _, goal := range []string{"doctor", "check", "dflow", "synth", "netlist"} {
		wantStatus(0, "", "--design", "pipe", "--profile", "fast", goal)
	}
	outputs, err := filepath.Glob(filepath.Join(project, "build/aak-toml/pipe/fast/*/design.sp"))
	if err != nil || len(outputs) != 1 {
		t.Fatalf("expected one netlist, found %v (%v)", outputs, err)
	}
	out := filepath.Dir(outputs[0])
	checkArgs := func(trace, cnf string, suffix ...string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, trace+".argv"))
		want := append([]string{"-cnf=" + cnf}, args...)
		want = append(want, suffix...)
		got := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s argv = %#v, want %#v (%v)", trace, got, want, err)
		}
	}
	cnf := filepath.Join(out, "project.conf")
	entry := filepath.Join(project, "entry.act")
	checkArgs("adepend", cnf, "-Vconfig", entry)
	checkArgs("dflowmap", cnf, "map flag", "-p", "ns::unit<1, 2>", "-o", "map", "./entry.act")
	stage := func(name string) string {
		t.Helper()
		path, err := filepath.EvalSymlinks(filepath.Join(out, name, "current"))
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	decomp, ring := stage("decomp"), stage("ring")
	checkArgs("synth2-decomp", "local.conf", "-F", "decomp", "decomp flag", "-p", "ns::unit<1, 2>",
		"-e", filepath.Join(decomp, "expressions.act"), "-o", "design.act", filepath.Join(stage("dflow"), "map/entry_chp.act"))
	checkArgs("synth2-ring", "local.conf", "-ref=1", "-F", "ring", "-C", "bd", "ring flag", "-p", "decomp_unit",
		"-e", filepath.Join(ring, "expressions.act"), "-o", "design.act", filepath.Join(decomp, "design.act"))
	checkArgs("actflat", cnf, "-ref=3", "-p", "ring_result", filepath.Join(ring, "design.act"))
	data, err := os.ReadFile(filepath.Join(root, "prs2net.argv"))
	if err != nil {
		t.Fatal(err)
	}
	netArgs := strings.Split(string(data), "\x00")
	checkArgs("prs2net", cnf, "-Tsky130l", "-ref=3", "net flag", "-p", "ring_result", "-o", netArgs[len(netArgs)-3], filepath.Join(ring, "design.act"))
	includes := "include \"" + filepath.Join(project, "b.conf") + "\"\ninclude \"" + filepath.Join(project, "a.conf") + "\"\n"
	for _, file := range []string{cnf, filepath.Join(decomp, "local.conf"), filepath.Join(ring, "local.conf")} {
		data, err := os.ReadFile(file)
		if err != nil || !strings.HasPrefix(string(data), includes) {
			t.Fatalf("%s configuration = %q (%v)", file, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(project, "injected")); !os.IsNotExist(err) {
		t.Fatalf("argument was treated as Make or shell code: %v", err)
	}
	deps := filepath.Join(out, "source.d")
	if err := os.Remove(deps); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(project, "Makefile"), deps); err != nil {
		t.Fatal(err)
	}
	wantStatus(1, "Unsafe TOML build paths", "check")
	if err := os.Remove(deps); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(out, out+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out+".saved", out); err != nil {
		t.Fatal(err)
	}
	wantStatus(1, "Unsafe TOML build paths", "check")
	combo := filepath.Dir(out)
	if err := os.Rename(combo, combo+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(combo+".saved", combo); err != nil {
		t.Fatal(err)
	}
	wantStatus(1, "must be a real directory", "check")
}
