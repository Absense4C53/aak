#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-sim-limit-test.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
ulimit -c 0
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)

export ACT_HOME="$work/act"
mkdir -p act/bin
cat > act/bin/actsim <<'EOF'
#!/bin/sh
set -eu
printf 'soft=%s hard=%s\n' "$(ulimit -Sf)" "$(ulimit -Hf)"
if test "${AAK_TEST_PASS_FIRST:-0}" = 1; then
    printf '[0] <main_test> ACT_TEST_PASS\n'
fi
if test "${AAK_TEST_OVERFLOW:-0}" = 1; then
    dd if=/dev/zero bs=1024 count=1024
fi
if test "${AAK_TEST_PASS_FIRST:-0}" != 1; then
    printf '[0] <main_test> ACT_TEST_PASS\n'
fi
EOF
chmod +x act/bin/actsim

index=0
run_case() {
    local name=$1 soft=$2 hard=$3 limit=$4 expected_soft=$5 overflow=${6:-0}
    local expected_status=0 status=0 project
    index=$((index+1))
    project=$work/project-$index
    mkdir -p "$project/src" "$project/tests"
    touch "$project/src/main.act" "$project/tests/main_test.act"
    cat > "$project/aak.toml" <<'EOF'
schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
sim_test = "main_test"
sim_timeout = "3s"
EOF
    if [[ $overflow == 1 ]]; then
        expected_status=1
    fi
    AAK_TEST_OVERFLOW=$overflow /bin/sh -eu -c '
        ulimit -Sf "$1"
        ulimit -Hf "$2"
        limit=$3
        shift 3
        exec timeout -k 1s 10s "$@" --sim-log-limit "$limit" test main_test
    ' sh "$soft" "$hard" "$limit" "$work/aak" --project-dir "$project" \
        > "$project/aak.log" 2>&1 || status=$?

    local -a logs
    logs=("$project"/build/aak-toml/main/default/*/tests/main_test/run.*/sim.log)
    if [[ $status != "$expected_status" ]]; then
        printf '%s: expected exit %s, got exit %s\n' "$name" "$expected_status" "$status" >&2
        tail -c 4096 "$project/aak.log" >&2
        exit 1
    fi
    if [[ ${#logs[@]} -ne 1 ]] || ! grep -axq "soft=$expected_soft hard=$hard" "${logs[0]}"; then
        printf '%s: expected simulator limits soft=%s hard=%s\n' "$name" "$expected_soft" "$hard" >&2
        tail -c 4096 "$project/aak.log" >&2
        for log in "${logs[@]}"; do head -c 256 "$log" >&2; done
        exit 1
    fi
    if [[ $overflow == 1 ]]; then
        if ! grep -Fq "log size limit exceeded (256 bytes)" "$project/aak.log" ||
            [[ $(stat -c %s "${logs[0]}") -ne 256 ]]; then
            printf '%s: expected the 256 byte log cap to stop simulation output\n' "$name" >&2
            tail -c 4096 "$project/aak.log" >&2
            exit 1
        fi
    else
        if ! grep -Fq 'main_test: PASS' "$project/aak.log"; then
            printf '%s: missing PASS line\n' "$name" >&2
            tail -c 4096 "$project/aak.log" >&2
            exit 1
        fi
    fi
    printf '%s passed\n' "$name"
}

run_case 'Low soft limit' 64 131072 67108864 64
run_case 'Low hard limit' 128 128 67108864 128
run_case 'High inherited limit' 131072 131072 67108864 131072
run_case 'Output exceeding the log cap under a low soft limit' 64 131072 256 64 1

run_filesystem_limit_case() {
    local name=$1 soft=$2 hard=$3 limit=$4 expected_soft=$5
    local status=0 project
    index=$((index+1))
    project=$work/project-$index
    mkdir -p "$project/src" "$project/tests"
    touch "$project/src/main.act" "$project/tests/main_test.act"
    cat > "$project/aak.toml" <<'EOF'
schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
sim_test = "main_test"
sim_timeout = "3s"
EOF
    AAK_TEST_OVERFLOW=1 AAK_TEST_PASS_FIRST=1 /bin/sh -eu -c '
        ulimit -Sf "$1"
        ulimit -Hf "$2"
        limit=$3
        shift 3
        exec timeout -k 1s 10s "$@" --sim-log-limit "$limit" test main_test
    ' sh "$soft" "$hard" "$limit" "$work/aak" --project-dir "$project" \
        > "$project/aak.log" 2>&1 || status=$?

    local -a logs
    logs=("$project"/build/aak-toml/main/default/*/tests/main_test/run.*/sim.log)
    if [[ $status == 0 ]] || [[ ${#logs[@]} -ne 1 ]]; then
        printf '%s: expected failure with one simulation log, got exit %s and %s logs\n' \
            "$name" "$status" "${#logs[@]}" >&2
        tail -c 4096 "$project/aak.log" >&2
        exit 1
    fi
    if ! grep -axq "soft=$expected_soft hard=$hard" "${logs[0]}"; then
        printf '%s: expected simulator limits soft=%s hard=%s\n' "$name" "$expected_soft" "$hard" >&2
        tail -c 4096 "$project/aak.log" >&2
        exit 1
    fi
    if [[ $(stat -c %s "${logs[0]}") -gt $((soft * 1024)) ]]; then
        printf '%s: simulation log exceeded the inherited %s byte limit\n' \
            "$name" "$((soft * 1024))" >&2
        exit 1
    fi
    if ! grep -Fq 'ACT_TEST_PASS' "${logs[0]}"; then
        printf '%s: expected the simulator to write PASS before exceeding the file limit\n' "$name" >&2
        exit 1
    fi
    if grep -Fq 'main_test: PASS' "$project/aak.log" || grep -Fq 'main_test: PASS' "${logs[0]}"; then
        printf '%s: reported PASS after output exceeded the inherited file size limit\n' "$name" >&2
        tail -c 4096 "$project/aak.log" >&2
        exit 1
    fi
    printf '%s passed\n' "$name"
}

run_filesystem_limit_case 'Output exceeding an inherited file limit below the log cap' 64 131072 67108864 64
