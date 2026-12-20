#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-toml-test-act.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
cd -- "$work"
ulimit -c 0
ulimit -f 2048
export XDG_CACHE_HOME=$work/cache
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir src tests generated cfg
cp "$repo/example/src/main.act" src/
cp "$repo/example/tests/main_test.act" tests/
sed '/log("ACT_TEST_PASS")/i\        log("PTYPE_RESULT=", received);' \
    "$repo/example/tests/main_prs_test.act" > tests/main_prs_test.act
sed 's/value \^ 3/value ^ 6/' src/main.act > src/alt.act
sed -e 's@src/main.act@src/alt.act@' -e 's/main_test/alt_test/' \
    -e 's/received = 1,/received = 4,/' -e 's/received = 10,/received = 15,/' \
    -e 's/received = 6,/received = 3,/' -e '/log("ACT_TEST_PASS")/i\        log("ALT_RESULT=", received);' \
    tests/main_test.act > tests/alt_test.act
sed -i '/log("ACT_TEST_PASS")/i\        log("CHP_RESULT=", received);' tests/main_test.act
cat > tests/import_prs_test.act <<'EOF'
import globals;
import "aak_dut.act";
import "sim/file.act";

defproc vectors()
{
    ring_main dut;
    int<32> values, expected;
    int<4> send, received;
    chp {
        dut.L!2; dut.R?received; assert(received = 1, "first DUT transaction");
        values := sim::file::openr(0);
        expected := sim::file::openr(1);
        assert(values != 0 & expected != 0, "open vectors");
        send := int(sim::file::read(values), 4);
        dut.L!send; dut.R?received;
        log("DUT_VECTOR_RESULT=", received);
        assert(int(received, 64) = sim::file::read(expected), "wrong DUT vector result");
        assert(sim::file::closer(values) & sim::file::closer(expected), "close vectors");
        log("ACT_TEST_PASS")
    }
}
EOF
cat > tests/vectors.sim <<'EOF'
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
cat > aak.toml <<'EOF'
schema_version = 1
default_design = "logic"

[designs.logic]
profiles = ["default", "split"]
default_profile = "default"
sim_test = "suite/chp"
prs_test = "suite/import"
act_configs = ["cfg/files.conf"]

[designs.other]
source = "src/alt.act"

[profiles.split]
synth_mode = "decomp"

[tests."suite/chp"]
design = "logic"
source = "tests/main_test.act"

[tests."suite/import"]
design = "logic"
source = "tests/import_prs_test.act"
top = "vectors"
sim = "tests/vectors.sim"
inputs = [
    {source = "generated/vector 0.txt", target = "_infile_.0"},
    {source = "generated/expected.txt", target = "by value/expected output.txt"},
]

[tests."suite/ptype"]
design = "logic"
profile = "split"
source = "tests/main_prs_test.act"
dut = "ptype"

[tests."other/chp"]
design = "other"
source = "tests/alt_test.act"
EOF

aak() {
    if ! "$work/aak" --timeout 25s "$@" > aak.out 2> aak.err; then
        tail -c 4096 aak.out aak.err >&2
        return 1
    fi
}

# Generate vectors externally after registration and before each run.
generate() {
    awk -v input="$1" -v expected="$2" 'BEGIN { print input > "generated/vector 0.txt"; print expected > "generated/expected.txt" }'
}

check_log() {
    grep -Eq "$2[[:space:]]*$" "$1" || { tail -c 4096 "$1" >&2; return 1; }
}

generate 5 6
printf 'unrelated\n' > generated/unused.txt
aak sim
chp=(build/aak-toml/logic/default/*/tests/suite/chp/run.*/sim.log)
test "${#chp[@]}" -eq 1
check_log "${chp[0]}" 'CHP_RESULT=6'

aak sim-prs
imports=(build/aak-toml/logic/default/*/tests/suite/import/run.*)
test "${#imports[@]}" -eq 1
run=${imports[0]}
check_log "$run/sim.log" 'DUT_VECTOR_RESULT=6'
grep -Fxq 'Reset: 0' "$run/sim.log"
cmp 'generated/vector 0.txt' "$run/_infile_.0"
cmp generated/expected.txt "$run/by value/expected output.txt"
test ! -e "$run/unused.txt"
grep -Fxq 'get Reset' "$run/commands"
grep -Eq '^import "/[^"]*/ring/run\.[^"/]+/design\.act";$' "$run/aak_dut.act"

ring=(build/aak-toml/logic/default/*/ring/current)
snapshot() {
    readlink -- "${ring[0]}"
    stat -Lc '%i %y' "${ring[0]}/design.act" "${ring[0]}/expressions.act"
}
snapshot > before
generate 9 10
printf '\ncycle\n' >> tests/vectors.sim
sed -i '/^top = "vectors"/a sim_timeout = "10s"' aak.toml
aak test suite/import
imports=(build/aak-toml/logic/default/*/tests/suite/import/run.*)
test "${#imports[@]}" -eq 2
for next in "${imports[@]}"; do
    if [[ $next != "$run" ]]; then
        check_log "$next/sim.log" 'DUT_VECTOR_RESULT=10'
        cmp 'generated/vector 0.txt' "$next/_infile_.0"
        cmp "$run/aak_dut.act" "$next/aak_dut.act"
    fi
done
check_log "$run/sim.log" 'DUT_VECTOR_RESULT=6'
snapshot | cmp before -

aak --profile default test
printf 'suite/chp: PASS\nsuite/import: PASS\n' | cmp <(sed -nE 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/p' aak.out) -
aak test
printf 'suite/chp: PASS\nsuite/import: PASS\nsuite/ptype: PASS\n' | cmp <(sed -nE 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/p' aak.out) -
aak test --all
printf 'suite/chp: PASS\nsuite/import: PASS\nsuite/ptype: PASS\nother/chp: PASS\n' | cmp <(sed -nE 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/p' aak.out) -
ptype=(build/aak-toml/logic/split/*/tests/suite/ptype/run.*/sim.log)
other=(build/aak-toml/other/default/*/tests/other/chp/run.*/sim.log)
test "${#ptype[@]}" -eq 2
test "${#other[@]}" -eq 1
for log in "${ptype[@]}"; do
    check_log "$log" 'PTYPE_RESULT=6'
    grep -Fq 'main_prs_test<@ring_decomp_main> bench' "${log%/sim.log}/top.act"
done
check_log "${other[0]}" 'ALT_RESULT=3'
snapshot | cmp before -

generate 9 11
status=0
"$work/aak" --timeout 12s test suite/import > aak.out 2> aak.err || status=$?
test "$status" -eq 1
grep -Fq 'wrong DUT vector result' aak.err
log=$(sed -n 's/^aak: test failed: suite\/import .* (log: \(.*\))$/\1/p' aak.err)
test -f "$log"
check_log "$log" 'DUT_VECTOR_RESULT=10'
snapshot | cmp before -
echo 'Real ACT verified CHP and synthesized PRS outputs, import/ptype binding, native commands, external vectors and synthesis reuse.'
