#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-init-act.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
cd -- "$work"
ulimit -c 0
ulimit -f 2048
export XDG_CACHE_HOME=$work/cache
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir project
cd project
run_aak() {
    if ! timeout -k 1s 30s "$work/aak" --timeout 30s "$@" > "$work/aak.out" 2> "$work/aak.err"; then
        tail -c 4096 "$work/aak.out" "$work/aak.err" >&2
        return 1
    fi
}
expect_output() {
    local message=$1
    shift
    if ! run_aak "$@"; then
        return 1
    fi
    grep -Fq -- "$message" "$work/aak.out"
}
latest_run() {
    local pattern=$1
    local path
    path=$(ls -td $pattern | head -n 1)
    test -n "$path"
    printf '%s\n' "$path"
}

run_aak init
test -f aak.toml
test ! -e aak.config.mk
test ! -e Makefile.aak
test -f src/main.act
test -f tests/main_test.act
test -f tests/main_prs_test.act
test -f .gitignore
test "$(find . -type f | wc -l)" -eq 5

run_aak doctor
run_aak check
run_aak synth
ring_product=$(tail -n 1 "$work/aak.out")
test -s "$ring_product"
[[ $ring_product == "$PWD"/build/aak-toml/main/default/*/ring/current/design.act ]]
expect_output 'main_test: PASS' sim
expect_output 'main_prs_test: PASS' sim-prs
run_aak test --all
printf 'main_prs_test: PASS\nmain_test: PASS\n' | cmp - <(sed -nE 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/p' "$work/aak.out")
run_aak list designs
printf 'main\tchp\n' | cmp - "$work/aak.out"
run_aak list profiles
printf 'default\n' | cmp - "$work/aak.out"
run_aak list tests
printf 'main_prs_test\tmain\tprs\t-\nmain_test\tmain\tchp\t-\n' | cmp - "$work/aak.out"

cat >> aak.toml <<'EOF'

[profiles.split]
synth_mode = "decomp"

[designs.alt]
source = "src/alt.act"
top = "alt"
flow = "chp"
profiles = ["default", "split"]
default_profile = "default"
act_configs = ["cfg/files.conf"]

[tests."alt/chp"]
design = "alt"
source = "tests/alt_chp_test.act"

[tests."alt/vectors"]
design = "alt"
source = "tests/alt_vectors_prs_test.act"
sim = "tests/alt_vectors.sim"
inputs = [
    { source = "generated/vector 0.txt", target = "_infile_.0" },
    { source = "generated/expected.txt", target = "by value/expected output.txt" },
]
EOF
mkdir cfg generated
cat > src/alt.act <<'EOF'
interface alt_io(chan?(int<4>) L; chan!(int<4>) R);

defproc alt(chan?(int<4>) L; chan!(int<4>) R) :> alt_io { L -> L, R -> R }
{
    int<4> value;
    chp {
        *[ L?value; R!(value ^ 5) ]
    }
}
EOF
cat > tests/alt_chp_test.act <<'EOF'
import "src/alt.act";

defproc alt_chp_test()
{
    alt dut;
    int<4> received;
    chp {
        dut.L!3; dut.R?received; assert(received = 6, "input 3");
        log("ALT_CHP_PASS");
        log("ACT_TEST_PASS")
    }
}
EOF
cat > tests/alt_vectors_prs_test.act <<'EOF'
import globals;
import "aak_dut.act";
import "sim/file.act";

defproc alt_vectors_prs_test()
{
    ring_alt dut;
    int<32> values, expected;
    int<4> send, received;
    chp {
        dut.L!3; dut.R?received; assert(received = 6, "first DUT transaction");
        values := sim::file::openr(0);
        expected := sim::file::openr(1);
        assert(values != 0 & expected != 0, "open vectors");
        send := int(sim::file::read(values), 4);
        dut.L!send; dut.R?received;
        log("ALT_VECTOR_RESULT=", received);
        assert(int(received, 64) = sim::file::read(expected), "wrong DUT vector result");
        assert(sim::file::closer(values) & sim::file::closer(expected), "close vectors");
        log("ACT_TEST_PASS")
    }
}
EOF
cat > tests/alt_vectors.sim <<'EOF'
mode reset
set Reset 1
cycle
mode run
set Reset 0
get Reset
cycle
EOF
cat > cfg/files.conf <<'EOF'
begin sim
begin file
string_table name_table "_infile_.0" "by value/expected output.txt"
end
end
EOF
printf '%s\n' 9 > 'generated/vector 0.txt'
printf '%s\n' 12 > generated/expected.txt

run_aak list designs
printf 'alt\tchp\nmain\tchp\n' | cmp - "$work/aak.out"
run_aak list profiles
printf 'default\nsplit\n' | cmp - "$work/aak.out"
run_aak list tests
printf 'alt/chp\talt\tchp\t-\nalt/vectors\talt\tprs\t-\nmain_prs_test\tmain\tprs\t-\nmain_test\tmain\tchp\t-\n' | cmp - "$work/aak.out"

run_aak --design alt --profile split synth
split_product=$(tail -n 1 "$work/aak.out")
[[ $split_product == "$PWD"/build/aak-toml/alt/split/*/ring/current/design.act ]]
test -s "$split_product"
test -s "${split_product%/ring/current/design.act}/decomp/current/design.act"
expect_output 'alt/chp: PASS' --design alt --profile split test alt/chp

expect_output 'alt/vectors: PASS' --design alt test alt/vectors
log=$(latest_run "build/aak-toml/alt/default/*/tests/alt/vectors/run.*/sim.log")
grep -Eq 'ALT_VECTOR_RESULT=12[[:space:]]*$' "$log"
grep -Fxq 'Reset: 0' "$log"
run_dir=${log%/sim.log}
cmp 'generated/vector 0.txt' "$run_dir/_infile_.0"
cmp generated/expected.txt "$run_dir/by value/expected output.txt"

printf '%s\n' 7 > 'generated/vector 0.txt'
printf '%s\n' 2 > generated/expected.txt
expect_output 'alt/vectors: PASS' --design alt test alt/vectors
log=$(latest_run "build/aak-toml/alt/default/*/tests/alt/vectors/run.*/sim.log")
grep -Eq 'ALT_VECTOR_RESULT=2[[:space:]]*$' "$log"
run_dir=${log%/sim.log}
cmp 'generated/vector 0.txt' "$run_dir/_infile_.0"
cmp generated/expected.txt "$run_dir/by value/expected output.txt"

run_aak test --all
printf 'alt/chp: PASS\nalt/vectors: PASS\nmain_prs_test: PASS\nmain_test: PASS\n' | cmp - <(sed -nE 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/p' "$work/aak.out")

run_aak --design alt --profile split clean
test ! -e build/aak-toml/alt/split
test -n "$(find build/aak-toml/alt/default -name sim.log -print -quit)"
test -n "$(find build/aak-toml/main/default -name sim.log -print -quit)"
run_aak --design alt clean
test ! -e build/aak-toml/alt
test -n "$(find build/aak-toml/main/default -name sim.log -print -quit)"
run_aak clean
test ! -e build/aak-toml
test -f aak.toml
echo 'Real ACT verified the init template, new design, profile and tests, external vectors, listings and scoped cleanup'
