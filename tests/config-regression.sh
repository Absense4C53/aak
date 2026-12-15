#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-config-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
ulimit -c 0
ulimit -f 128
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES

mkdir src tests cfg
cp -- "$repo/aak.config.mk" .
cp -- "$repo/tests/main_test.act" tests/
sed '/    int<4> value;/i\    pint i; i=0;\n    *[ i < 3 -> i=i+1; ]' "$repo/src/main.act" > src/main.act
sed '/^template</i\defproc config_helper() { chp { log("AAK_CONFIG_CHP") } }\n' \
    "$repo/tests/main_prs_test.act" | sed '/^    DUT dut;/a\    config_helper helper;' > tests/main_prs_test.act

cat > cfg/user.conf <<'EOF'
int act.max_loop_iterations 1
string level.default "hse"
string_table level.types.chp "config_helper<>"
EOF
printf 'string synth.expropt.cache.local "%s/user-cache"\n' "$work" >> cfg/user.conf
printf 'include "%s/cfg/leaf.conf"\n' "$work" > cfg/entry.conf
cp -- "$repo/experiments/m1.1-act-config/fixtures/b.conf" cfg/leaf.conf

run_make() {
    timeout -k 1s 20s make -j2 -f "$repo/Makefile.aak" SIM_TIMEOUT=4s "$@" > make.log 2>&1
}

build() {
    if ! run_make "$@"; then
        tail -25 make.log >&2
        exit 1
    fi
}

expect_failure() {
    local message=$1 status=0
    shift
    run_make "$@" || status=$?
    if [[ $status != 2 ]] || ! grep -Fq -- "$message" make.log; then
        printf 'Expected Make failure with %s, got exit %s\n' "$message" "$status" >&2
        tail -25 make.log >&2
        exit 1
    fi
}

configs=('ACT_CONFIGS=cfg/user.conf cfg/entry.conf' 'CONFIG_DEPS=cfg/leaf.conf')
build "${configs[@]}" check test
grep -Fq 'main_test: PASS' make.log
grep -Fq 'main_prs_test: PASS' make.log
out=$(dirname -- build/aak/*/source.d)
grep -Fq 'AAK_CONFIG_CHP' "$out/tests/main_prs_test/current/sim.log"
ring=$(readlink -- "$out/ring/current")
grep -Fxq "string synth.expropt.cache.local \"$work/$out/ring/$ring/cache\"" "$out/ring/current/local.conf"
test -d "$out/ring/current/cache"
test ! -e "$work/user-cache"
printf '%s\n' 'CHP, PRS harness, and ring configuration passed'

snapshot() {
    stat -c '%i %y' "$out/source.d" "$out/checked.act"
    readlink -- "$out/ring/current"
}

snapshot > before
build "${configs[@]}" check synth
snapshot > after
cmp before after

printf 'int act.max_loop_iterations 9\n' > cfg/leaf.conf
build "${configs[@]}" check synth
snapshot > after
paste before after | awk -F '\t' '$1 == $2 { exit 1 }'
cp -- after before
build "${configs[@]}" check synth
snapshot > after
cmp before after
printf '%s\n' 'Nested config edit rebuilt source.d, check and ring, and unchanged builds reused them'

printf 'int act.max_loop_iterations 1\n' > cfg/leaf.conf
for goal in check synth sim; do
    expect_failure 'loop iterations exceeded limit (1)' "${configs[@]}" "$goal"
done
expect_failure 'loop iterations exceeded limit (1)' "${configs[@]}" SYNTH_MODE=decomp synth

cp -- "$repo/experiments/m1.1-act-config/fixtures/b.conf" cfg/leaf.conf
build "${configs[@]}" SYNTH_MODE=decomp test
grep -Fq 'main_prs_test: PASS' make.log
printf '%s\n' 'Effective project limits verified in check, ring, decomp and CHP simulation'

ACT_STD_CMDLINE='-Vconfig -cnf=external.conf' expect_failure 'Remove -cnf from ACT_STD_CMDLINE' sim
expect_failure 'adepend received -cnf=external.conf in extra arguments' check 'ACT_FLAGS="-cnf=external.conf"'
expect_failure 'actsim received -cnf=external.conf in extra arguments' sim 'SIM_FLAGS="-cnf=external.conf"'
printf '%s\n' 'Conflicting configuration arguments rejected'
