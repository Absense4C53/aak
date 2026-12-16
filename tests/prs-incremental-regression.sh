#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-prs-incremental-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
ulimit -c 0
ulimit -f 1024
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir src tests
cp -- "$repo/aak.config.mk" .
printf 'import "src/bridge.act";\n' > src/main.act
printf 'import "src/leaf.act";\n' > src/bridge.act

write_design() {
    local mask=$1
    sed "s/value \^ 3/value ^ $mask/" "$repo/src/main.act" > src/leaf.act
}

cat > tests/main_prs_test.act <<'EOF'
import globals;
import "aak_dut.act";

template<ptype(main_io) DUT>
defproc main_prs_test()
{
    DUT dut;
    int<4> received;
    chp {
        dut.L!5; dut.R?received;
        log("AAK_PRS_RESULT=", received);
        log("ACT_TEST_PASS")
    }
}
EOF

run_make() {
    if ! timeout -k 1s 20s make -f "$repo/Makefile.aak" SIM_TIMEOUT=4s \
        FLOW=chp SIM_TEST=main_prs_test "$1" > make.log 2>&1; then
        tail -c 4096 make.log >&2
        return 1
    fi
    grep -Fq 'main_prs_test: PASS' make.log
}

check_result() {
    local expected=$((5 ^ mask))
    local log="$out/tests/main_prs_test/current/sim.log"
    if ! grep -Eq "AAK_PRS_RESULT=$expected[[:space:]]*$" "$log"; then
        printf '%s: expected DUT result %s, with ring/current at %s\n' \
            "$goal" "$expected" "$(readlink -- "$out/ring/current")" >&2
        grep -F 'AAK_PRS_RESULT=' "$log" >&2
        return 1
    fi
}

snapshot() {
    stat -c '%i %y' "$out/source.d" "$out/prs-flat.act"
    readlink -- "$out/ring/current"
}

mask=3
write_design "$mask"
for goal in sim sim-prs test-main_prs_test; do
    run_make "$goal"
    out=$(dirname -- build/aak/*/source.d)
    grep -Fq 'src/leaf.act' "$out/source.d"
    check_result
    snapshot > before

    # Keep the import newer than source.d on filesystems with coarse timestamps.
    sleep 1
    mask=$((mask + 2))
    write_design "$mask"
    run_make "$goal"
    check_result
    snapshot > after
    paste before after | awk -F '\t' '$1 == $2 { exit 1 }'

    run_make "$goal"
    check_result
    snapshot > reused
    cmp after reused
    printf '%s rebuilt source.d, ring and prs-flat.act after a transitive import edit, then reused them\n' "$goal"
done
