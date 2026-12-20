#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-prs-incremental-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -c 0
ulimit -f 1024
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

mkdir src tests
printf 'import "src/bridge.act";\n' > src/main.act
printf 'import "src/leaf.act";\n' > src/bridge.act
cat > aak.toml <<'EOF'
schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
prs_test = "main_prs_test"
sim_timeout = "4s"
[tests.main_prs_test]
source = "tests/main_prs_test.act"
dut = "ptype"
EOF

write_design() {
    local mask=$1
    sed "s/value \^ 3/value ^ $mask/" "$repo/example/src/main.act" > src/leaf.act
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

run_goal() {
    local selector=$1
    local -a args
    case $selector in
        'test main_prs_test') args=(test main_prs_test) ;;
        'test --all') args=(test --all) ;;
        'sim-prs') args=(sim-prs) ;;
        *) printf 'unknown selector %s\n' "$selector" >&2; return 1 ;;
    esac
    if ! timeout -k 1s 20s "$work/aak" --timeout 20s "${args[@]}" > aak.log 2>&1; then
        tail -c 4096 aak.log >&2
        return 1
    fi
    grep -Fq 'main_prs_test: PASS' aak.log
}

check_result() {
    local expected=$((5 ^ mask))
    local log
    log=$(ls -t "$out"/tests/main_prs_test/run.*/sim.log | head -n 1)
    if ! grep -Eq "AAK_PRS_RESULT=$expected[[:space:]]*$" "$log"; then
        printf '%s: expected DUT result %s, with ring/current at %s\n' \
            "$selector" "$expected" "$(readlink -- "$out/ring/current")" >&2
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
for selector in 'test main_prs_test' 'test --all' 'sim-prs'; do
    run_goal "$selector"
    out=$(dirname -- build/aak-toml/main/default/*/source.d)
    grep -Fq 'src/leaf.act' "$out/source.d"
    check_result
    snapshot > before

    # Keep the import newer than source.d on filesystems with coarse timestamps.
    sleep 1
    mask=$((mask + 2))
    write_design "$mask"
    run_goal "$selector"
    check_result
    snapshot > after
    paste before after | awk -F '\t' '$1 == $2 { exit 1 }'

    run_goal "$selector"
    check_result
    snapshot > reused
    cmp after reused
    printf '%s rebuilt source.d, ring and prs-flat.act after a transitive import edit, then reused them\n' "$selector"
done
