#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-toml-test-exec.XXXXXXXX)
declare -A jobs=()
cleanup() {
    for pid in "${jobs[@]}"; do kill -TERM "$pid" 2>/dev/null || :; done
    wait || :
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
cd -- "$work"
ulimit -c 0
ulimit -f 1024
export ACT_HOME=$work/act XDG_CACHE_HOME=$work/cache AAK_REGRESSION=$work
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES
mkdir -p act/bin tests generated
touch tests/{first,second,fixed,last}.act
printf 'input with spaces\n' > 'generated/vector #1 [x].txt'
printf 'custom native command\n' > tests/first.sim

cat > act/bin/actsim <<'EOF'
#!/bin/bash
set -euo pipefail
exec 9>"$AAK_REGRESSION/simulator.lock"
flock -n 9 || { echo 'simulations overlapped'; exit 1; }
top=${!#}
printf 'start %s\n' "$top" >> "$AAK_REGRESSION/trace"
if [[ $top == first ]]; then
    grep -Fx 'input with spaces' 'nested/input #1 [x].txt'
    grep -Fx 'custom native command'
    printf '%s\n' "$*" | grep -F 'sim flag $#'
fi
case ${AAK_CASE:-} in
    fail)
        if [[ $top == second ]]; then
            printf '[0] <%s> ACT_TEST_PASS\n' "$top"
            echo 'ASSERTION failed: mock bad result'
            exit 0
        fi
        ;;
    budget)
        if [[ $top == first ]]; then sleep .75; else sleep 1.25; fi
        ;;
    timer)
        printf '[0] <%s> ACT_TEST_PASS\n' "$top"
        sleep 10
        ;;
    cancel)
        trap 'touch "$AAK_REGRESSION/term"; while :; do sleep .1; done' TERM
        printf '%s\n' "$$" > "$AAK_REGRESSION/pid"
        touch "$AAK_REGRESSION/ready"
        sleep 15
        ;;
    overflow)
        printf '[0] <%s> ACT_TEST_PASS\n' "$top"
        head -c 4096 /dev/zero
        ;;
esac
printf '[0] <%s> ACT_TEST_PASS\n' "$top"
printf 'end %s\n' "$top" >> "$AAK_REGRESSION/trace"
EOF
chmod +x act/bin/actsim
cat > aak.toml <<'EOF'
schema_version = 1
default_design = "main"
[designs.main]
profiles = ["default", "fast"]
default_profile = "default"
sim_test = "nested/first"
[designs.other]
[profiles.fast]
[tests."nested/first"]
design = "main"
source = "tests/first.act"
sim = "tests/first.sim"
sim_flags = ["sim flag $#"]
inputs = [{source = "generated/vector #1 [x].txt", target = "nested/input #1 [x].txt"}]
[tests."nested/second"]
design = "main"
source = "tests/second.act"
sim_timeout = ".5s"
[tests.fixed]
design = "main"
source = "tests/fixed.act"
profile = "fast"
[tests.last]
design = "other"
source = "tests/last.act"
EOF
cp aak.toml original.toml

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    for log in "$work"/*.out "$work"/*.err; do tail -c 2048 "$log" >&2; done
    exit 1
}
expect() {
    local want=$1 message=$2 status=0
    shift 2
    "$work/aak" "$@" > case.out 2> case.err || status=$?
    [[ $status == "$want" ]] || fail "exit $status, expected $want for $*"
    [[ -z $message ]] || grep -Fq -- "$message" case.err || fail "missing $message"
}
check_trace() {
    printf '%s\n' "$@" | cmp - trace || fail 'unexpected simulator order'
}
failed_log() {
    sed -n 's/^aak: test failed: .* (log: \(.*\))$/\1/p' case.err
}

expect 1 'context deadline exceeded' --timeout 1ns test --all
test ! -e .aak-locks
test ! -e build
test ! -e trace

expect 0 '' --timeout 10s test --all
check_trace 'start first' 'end first' 'start second' 'end second' 'start fixed' 'end fixed' 'start last' 'end last'
printf 'nested/first: PASS\nnested/second: PASS\nfixed: PASS\nlast: PASS\n' |
    cmp - <(sed -E 's/^(.*: PASS) \(log: .*\/sim\.log\)$/\1/' case.out)
test "$(grep -Ec '^[^:]+: PASS \(log: /.*/run\.[^/]+/sim\.log\)$' case.out)" -eq 4
while IFS= read -r log; do test -f "$log"; done < <(sed -n 's/^.* (log: \(.*\))$/\1/p' case.out)
first=(build/aak-toml/main/default/*/tests/nested/first/run.*/sim.log)
test "${#first[@]}" -eq 1
grep -Fq 'sim flag $# -Wlang_subst:on' "${first[0]}"

cat >> aak.toml <<'EOF'
[designs.unresolved]
profiles = ["default", "fast"]
[tests.unresolved]
design = "unresolved"
source = "tests/last.act"
EOF
: > trace
expect 2 'ambiguous profile' test --all
test ! -s trace
cp original.toml aak.toml

AAK_CASE=fail expect 1 'nested/second (design main, profile default)' --timeout 10s test --all
check_trace 'start first' 'end first' 'start second'
log=$(failed_log)
test -f "$log"
grep -Fq 'mock bad result' "$log"
grep -Fq 'mock bad result' case.err
test "$(grep -c '^aak: test failed:' case.err)" -eq 1
grep -Fq 'make: ***' case.err
test "$(find build/aak-toml/main/default -path '*/first/run.*/sim.log' | wc -l)" -eq 2

: > trace
mv 'generated/vector #1 [x].txt' generated/saved
expect 1 'stage input' --timeout 8s sim
grep -Fq 'test failed: nested/first (design main, profile default)' case.err
grep -Fq 'vector #1 [x].txt' case.err
grep -Fq 'no such file or directory' case.err
! grep -Fq '(log:' case.err
test ! -s trace
test "$(find build/aak-toml/main/default -path '*/first/run.*' -name 'run.*' -type d | wc -l)" -eq 3
test "$(find build/aak-toml/main/default -path '*/first/run.*/sim.log' | wc -l)" -eq 2
mkfifo 'generated/vector #1 [x].txt'
expect 1 'must be a regular file' --timeout 8s sim
test ! -s trace
rm -- 'generated/vector #1 [x].txt'
mv generated/saved 'generated/vector #1 [x].txt'
printf -v long '%0256d' 0
sed -i "s@nested/input #1 \[x\].txt@$long@" aak.toml
expect 1 'file name too long' --timeout 8s sim
test ! -s trace
cp original.toml aak.toml
mv tests/first.sim tests/saved.sim
expect 1 'simulation commands:' --timeout 8s sim
test ! -s trace
mv tests/saved.sim tests/first.sim

AAK_CASE=timer expect 1 'exit status 124; whether SIM_TIMEOUT=.5s' --timeout 10s test nested/second
grep -Fq ACT_TEST_PASS case.err
test "$(grep -c '^aak: test failed:' case.err)" -eq 1
grep -Fq ACT_TEST_PASS "$(failed_log)"
AAK_CASE=overflow expect 1 'simulation log size limit exceeded (256 bytes)' --timeout 10s --sim-log-limit 256 test nested/second
log=$(failed_log)
test "$(stat -c %s "$log")" -eq 256
grep -aq ACT_TEST_PASS "$log"

# Time spent waiting for the combination lock and running the first test
# counts toward the same deadline as the second test.
sed -i '/^sim_timeout = "[.]5s"/d' aak.toml
combo=$work/.aak-locks/combinations/main/default
exec 8<>"$combo"
flock -x 8
: > trace
AAK_CASE=budget "$work/aak" --timeout 2.3s test --all 8>&- > budget.out 2> budget.err &
jobs[budget]=$!
sleep .75
test ! -s trace
flock -u 8
exec 8>&-
status=0
wait "${jobs[budget]}" || status=$?
unset 'jobs[budget]'
test "$status" -eq 1
grep -Fq 'aak: test command failed: context deadline exceeded' budget.err
grep -Fq 'aak: test cancelled: nested/second (design main, profile default): context canceled' budget.err
check_trace 'start first' 'end first' 'start second'
cp original.toml aak.toml

await_file() {
    local deadline=$((SECONDS+6))
    until [[ -e $1 ]]; do
        (( SECONDS < deadline )) || fail "missing $1"
        sleep .02
    done
}

AAK_CASE=cancel "$work/aak" --timeout 12s sim > canceled.out 2> canceled.err &
jobs[canceled]=$!
await_file ready
expect 1 'context deadline exceeded' --timeout 200ms test nested/first
kill -TERM "${jobs[canceled]}"
await_file term
expect 1 'project.lock' --timeout 200ms clean
expect 1 "$combo" --timeout 200ms test nested/first
status=0
wait "${jobs[canceled]}" || status=$?
unset 'jobs[canceled]'
test "$status" -eq 1
grep -Fq 'context canceled' canceled.err
test ! -e "/proc/$(cat pid)"
expect 0 '' --timeout 4s clean
test ! -e build/aak-toml
echo 'Mock tools verified selection, serial stop, input failures, distinct logs, shared deadlines, cancellation, reaping and lock release.'
