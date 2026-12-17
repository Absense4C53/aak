#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
if [[ ${ACT_HOME:-} != /* || ! -d $ACT_HOME ]]; then
    printf '%s\n' 'Set ACT_HOME to the absolute path of an installed ACT toolchain.' >&2
    exit 1
fi
export ACT_HOME GOTOOLCHAIN=local

failed=0
run_check() {
    local status
    printf '\n==> %s\n' "$*"
    if "$@"; then
        printf 'PASS %s\n' "$*"
    else
        status=$?
        printf 'FAIL %s (exit %s)\n' "$*" "$status" >&2
        failed=1
    fi
}

run_check go test -race -count=1 ./...
run_check go vet ./...
run_check bash tests/config-regression.sh
run_check bash tests/sim-limit-regression.sh
run_check bash tests/prs-incremental-regression.sh
run_check bash tests/build-inputs-regression.sh
run_check bash tests/toml-act-regression.sh
run_check timeout -k 5s 90s bash tests/toml-lock-clean-regression.sh
run_check timeout -k 5s 90s bash tests/toml-test-execution-regression.sh
run_check timeout -k 5s 120s bash tests/toml-test-act-regression.sh
run_check timeout -k 5s 150s bash tests/init-act-regression.sh
run_check timeout -k 5s 90s bash tests/ptype-wrapper-regression.sh

exit "$failed"
