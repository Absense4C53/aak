#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-config-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -c 0
ulimit -f 128
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir src tests cfg
cp -- "$repo/example/tests/main_test.act" tests/
sed '/    int<4> value;/i\    pint i; i=0;\n    *[ i < 3 -> i=i+1; ]' "$repo/example/src/main.act" > src/main.act
sed '/^template</i\defproc config_helper() { chp { log("AAK_CONFIG_CHP") } }\n' \
    "$repo/example/tests/main_prs_test.act" | sed '/^    DUT dut;/a\    config_helper helper;' > tests/main_prs_test.act

cat > cfg/user.conf <<'EOF'
int act.max_loop_iterations 1
string level.default "hse"
string_table level.types.chp "config_helper<>"
EOF
printf 'string synth.expropt.cache.local "%s/user-cache"\n' "$work" >> cfg/user.conf
printf 'include "%s/cfg/leaf.conf"\n' "$work" > cfg/entry.conf
cp -- "$repo/experiments/m1.1-act-config/fixtures/b.conf" cfg/leaf.conf

cat > aak.toml <<'EOF'
schema_version = 1

[defaults]
act_configs = ["cfg/user.conf", "cfg/entry.conf"]
config_deps = ["cfg/leaf.conf"]

[designs.main]
profiles = ["default", "split"]
default_profile = "default"

[profiles.split]
synth_mode = "decomp"

[tests.main_prs_test]
source = "tests/main_prs_test.act"
dut = "ptype"
EOF

run_aak() {
    timeout -k 1s 20s "$work/aak" --timeout 20s "$@" > aak.log 2>&1
}

build() {
    if ! run_aak "$@"; then
        tail -25 aak.log >&2
        exit 1
    fi
}

expect_failure() {
    local want=$1 message=$2 status=0
    shift 2
    run_aak "$@" || status=$?
    if [[ $status != "$want" ]] || ! grep -Fq -- "$message" aak.log; then
        printf 'Expected failure exit %s with %s, got exit %s\n' "$want" "$message" "$status" >&2
        tail -25 aak.log >&2
        exit 1
    fi
}

build check
build test
grep -Fq 'main_test: PASS' aak.log
grep -Fq 'main_prs_test: PASS' aak.log
out=$(dirname -- build/aak-toml/main/default/*/source.d)
grep -Fq 'AAK_CONFIG_CHP' "$out"/tests/main_prs_test/run.*/sim.log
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
build check
build synth
snapshot > after
cmp before after

printf 'int act.max_loop_iterations 9\n' > cfg/leaf.conf
build check
build synth
snapshot > after
paste before after | awk -F '\t' '$1 == $2 { exit 1 }'
cp -- after before
build check
build synth
snapshot > after
cmp before after
printf '%s\n' 'Nested config edit rebuilt source.d, check and ring, and unchanged builds reused them'

printf 'int act.max_loop_iterations 1\n' > cfg/leaf.conf
for goal in check synth sim; do
    expect_failure 1 'loop iterations exceeded limit (1)' "$goal"
done
expect_failure 1 'loop iterations exceeded limit (1)' --profile split synth

cp -- "$repo/experiments/m1.1-act-config/fixtures/b.conf" cfg/leaf.conf
build --profile split test
grep -Fq 'main_prs_test: PASS' aak.log
printf '%s\n' 'Effective project limits verified in check, ring, decomp and CHP simulation'

ACT_STD_CMDLINE='-Vconfig -cnf=external.conf' expect_failure 2 'remove -cnf from ACT_STD_CMDLINE' sim
cp -- aak.toml aak.toml.orig
sed -i '/^\[defaults\]/a act_flags = ["-cnf=external.conf"]' aak.toml
expect_failure 2 'use act_configs instead of -cnf' check
cp -- aak.toml.orig aak.toml
sed -i '/^\[defaults\]/a sim_flags = ["-cnf=external.conf"]' aak.toml
expect_failure 2 'use act_configs instead of -cnf' sim
mv -- aak.toml.orig aak.toml
printf '%s\n' 'Conflicting configuration arguments rejected'
