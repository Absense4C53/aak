#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-ptype.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
cd -- "$work"
ulimit -c 0
ulimit -f 2048
export XDG_CACHE_HOME=$work/cache
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir src tests
sed -n '1p' "$repo/src/main.act" > src/interface.act
{ printf 'import "src/interface.act";\n'; tail -n +2 "$repo/src/main.act"; } > src/main.act
sed -e 's/import "aak_dut.act";/import "src\/interface.act";/' \
    -e '/int<4> received;/a\    bool observed;' \
    -e '/log("ACT_TEST_PASS")/i\        observed+; log("PTYPE_RESULT=", received);' \
    "$repo/tests/main_prs_test.act" > tests/generic_prs_test.act
sed -e 's/import "src\/interface.act";/import "aak_dut.act";\ndefproc aak_test(bool probe) {}/' \
    -e 's/main_prs_test/collision_prs_test/' \
    tests/generic_prs_test.act > tests/collision_prs_test.act
sed -i 's/main_prs_test/generic_prs_test/' tests/generic_prs_test.act
cat > tests/observe.sim <<'EOF'
mode reset
set Reset 1
cycle
mode run
set Reset 0
cycle
get bench.observed
EOF
cat > aak.toml <<'EOF'
schema_version = 1
[tests.generic]
source = "tests/generic_prs_test.act"
dut = "ptype"
sim = "tests/observe.sim"
[tests.collision]
source = "tests/collision_prs_test.act"
dut = "ptype"
sim = "tests/observe.sim"
EOF

failed=0
run() {
    local name=$1
    shift
    if ! "$work/aak" --timeout 20s "$@" > "$name.out" 2> "$name.err"; then
        tail -c 4096 "$name.err" >&2
        failed=1
    fi
}

check_log() {
    local log=$1
    if ! grep -Eq 'PTYPE_RESULT=6[[:space:]]*$' "$log" ||
        ! grep -Fxq 'bench.observed: 1' "$log"; then
        tail -c 4096 "$log" >&2
        failed=1
    fi
}

for name in generic collision; do
    run "$name" test "$name"
    logs=(build/aak-toml/main/default/*/tests/"$name"/run.*/sim.log)
    check_log "${logs[0]}"
done

mv aak.toml saved.toml
cp "$repo/aak.config.mk" .
printf '\nPRS_TEMPLATE_TESTS = generic_prs_test collision_prs_test\n' >> aak.config.mk
for name in generic collision; do
    cp tests/observe.sim "tests/${name}_prs_test.sim"
    run "legacy-$name" test "${name}_prs_test"
    logs=(build/aak/*/tests/"${name}_prs_test"/current/sim.log)
    check_log "${logs[0]}"
done

if (( failed )); then exit 1; fi
echo 'Real ACT verified ptype DUT visibility and name collision handling in TOML and legacy mode, with the bench hierarchy and expected DUT output.'
