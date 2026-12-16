#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-sim-limit-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
ulimit -c 0
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES

export ACT_HOME="$work/act"
mkdir -p act/bin tests
cp -- "$repo/aak.config.mk" .
touch tests/main_test.act
cat > act/bin/actsim <<'EOF'
#!/bin/sh
set -eu
printf 'soft=%s hard=%s\n' "$(ulimit -Sf)" "$(ulimit -Hf)"
if test "${AAK_TEST_OVERFLOW:-0}" = 1; then
    dd if=/dev/zero bs=1024 count=1024
fi
printf '[0] <main_test> ACT_TEST_PASS\n'
EOF
chmod +x act/bin/actsim

run_case() {
    local name=$1 soft=$2 hard=$3 expected_soft=$4 overflow=${5:-0}
    local status=0 expected_status=0
    if [[ $overflow == 1 ]]; then
        expected_status=2
    fi
    AAK_TEST_OVERFLOW=$overflow /bin/sh -eu -c '
        ulimit -Sf "$1"
        ulimit -Hf "$2"
        shift 2
        exec timeout -k 1s 10s make -f "$1" SIM_TIMEOUT=3s sim > make.log 2>&1
    ' sh "$soft" "$hard" "$repo/Makefile.aak" || status=$?

    if [[ $status != "$expected_status" ]] ||
        ! grep -axq "soft=$expected_soft hard=$hard" build/aak/*/tests/main_test/current/sim.log ||
        ! grep -Fq "main_test: $(if [[ $overflow == 1 ]]; then echo FAIL; else echo PASS; fi)" make.log; then
        printf '%s: expected exit %s and simulator limits soft=%s hard=%s, got exit %s\n' \
            "$name" "$expected_status" "$expected_soft" "$hard" "$status" >&2
        tail -c 4096 make.log >&2
        exit 1
    fi
    if [[ $overflow == 1 ]]; then
        # sh uses blocks of at most 1024 bytes for ulimit -f.
        test "$(stat -c %s build/aak/*/tests/main_test/current/sim.log)" -le "$((soft * 1024))"
    fi
    printf '%s passed\n' "$name"
}

run_case 'Low soft limit' 64 131072 64
run_case 'Low hard limit' 128 128 128
run_case 'High inherited limit' 131072 131072 65536
run_case 'Output exceeding low soft limit' 64 131072 64 1
