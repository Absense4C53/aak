#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-lock-clean.XXXXXXXX)
declare -A jobs=()
cleanup() {
    for pid in "${jobs[@]}"; do kill -TERM "$pid" 2>/dev/null || :; done
    wait || :
    /usr/bin/rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -c 0
ulimit -f 1024

export ACT_HOME=$work/act XDG_CACHE_HOME=$work/cache TMPDIR=$work/tmp
export PATH=$work/mock:$PATH
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES
p=$work/project
other=$work/other
mkdir -p "$ACT_HOME/bin" "$work/mock" "$TMPDIR" "$p" "$other"
ln -s "$p" "$work/alias"
cat > "$p/aak.toml" <<'EOF'
schema_version = 1
default_design = "main"
[designs.main]
source = "design.act"
profiles = ["default", "dev"]
default_profile = "default"
[designs.second]
source = "design.act"
[profiles.dev]
EOF
cp -- "$p/aak.toml" "$other/aak.toml"
touch "$p/design.act" "$other/design.act"

cat > "$ACT_HOME/bin/adepend" <<'EOF'
#!/bin/sh
for arg do source=$arg; done
printf '%s:\n' "$source"
EOF

export AAK_GATE_HELPER=$work/gate.sh
cat > "$AAK_GATE_HELPER" <<'EOF'
if [[ -n ${AAK_GATE:-} ]]; then
    exec 9<> "$AAK_GATE/release"
    if [[ ${AAK_HOLD_TERM:-} == 1 ]]; then
        trap 'touch "$AAK_GATE/term"; IFS= read -r -u 9 || :; exit 99' TERM
    fi
    printf '%s\n' "$$" > "$AAK_GATE/tool.pid"
    touch "$AAK_GATE/entered"
    IFS= read -r -u 9
    exec 9>&-
fi
EOF
cat > "$ACT_HOME/bin/actflat" <<'EOF'
#!/bin/bash
set -eu
source "$AAK_GATE_HELPER"
if [[ ${AAK_FAIL:-} == 1 ]]; then echo 'mock ACT failure' >&2; exit 17; fi
echo checked
EOF
cat > "$work/mock/rm" <<'EOF'
#!/bin/bash
set -eu
case "${!#}" in /proc/self/fd/3/*) source "$AAK_GATE_HELPER";; esac
exec /usr/bin/rm "$@"
EOF
chmod +x "$ACT_HOME/bin/adepend" "$ACT_HOME/bin/actflat" "$work/mock/rm"

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    for log in "$work"/*.log; do tail -c 1024 "$log" >&2; done
    exit 1
}

start() {
    local label=$1 project=$2
    shift 2
    "$work/aak" --project-dir "$project" --timeout "${AAK_LIMIT:-15s}" "$@" > "$work/$label.log" 2>&1 &
    jobs[$label]=$!
}

finish() {
    local label=$1 want=$2 message=${3:-} status=0
    wait "${jobs[$label]}" || status=$?
    unset 'jobs[$label]'
    [[ $status == "$want" ]] || fail "$label exited $status, expected $want"
    [[ -z $message ]] || grep -Fq -- "$message" "$work/$label.log" || fail "$label missed diagnostic $message"
}

gate() {
    mkdir "$work/$1"
    mkfifo "$work/$1/release"
}

await_marker() {
    local label=$1 marker=$2 limit=$((SECONDS+7))
    until [[ -f $work/$label/$marker ]]; do
        (( SECONDS < limit )) || fail "$label missed marker $marker"
        sleep .02
    done
}

await_lock_fd() {
    local label=$1 lock=$2 limit=$((SECONDS+7)) fd
    local pid=${jobs[$label]}
    while (( SECONDS < limit )); do
        for fd in /proc/"$pid"/fd/*; do
            if [[ $(readlink -- "$fd" 2>/dev/null) == "$lock" ]]; then return; fi
        done
        kill -0 "$pid" 2>/dev/null || fail "$label exited before opening $lock"
        sleep .02
    done
    fail "$label did not open $lock"
}

release() {
    # Bound the writer as well if the process unexpectedly closed the FIFO.
    timeout 3s bash -c 'printf "go\n" > "$1"' _ "$work/$1/release"
}

project_lock=$p/.aak-locks/project.lock
combo_lock=$p/.aak-locks/combinations/main/default
tree=$p/build/aak-toml

gate first
AAK_GATE=$work/first start first "$p" check
await_marker first entered

AAK_LIMIT=250ms start blocked "$work/alias" check
finish blocked 1 "$combo_lock"
grep -Fq 'context deadline exceeded' "$work/blocked.log"

start queued "$p" check
await_lock_fd queued "$combo_lock"
kill -TERM "${jobs[queued]}"
finish queued 1 'context canceled'

for label in profile design other-project; do gate "$label"; done
AAK_GATE=$work/profile start profile "$p" --profile dev check
AAK_GATE=$work/design start design "$p" --design second check
AAK_GATE=$work/other-project start other-project "$other" check
await_marker profile entered
await_marker design entered
await_marker other-project entered
release profile
release design
release other-project
finish profile 0
finish design 0
finish other-project 0
echo 'Mock ACT builds overlapped across profiles, designs and projects, while a canonical alias shared the combination lock'

AAK_LIMIT=250ms start blocked-clean "$p" --design main --profile default clean
finish blocked-clean 1 "$project_lock"
grep -Fq 'context deadline exceeded' "$work/blocked-clean.log"

# A different fingerprint still shares the same combination lock.
gate next
ACT_STD_CMDLINE=-Vconfig AAK_GATE=$work/next start next "$p" check
await_lock_fd next "$combo_lock"
test ! -e "$work/next/entered"
release first
finish first 0
await_marker next entered

gate cleaner
AAK_GATE=$work/cleaner start cleaner "$p" --design main --profile default clean
await_lock_fd cleaner "$project_lock"
test ! -e "$work/cleaner/entered"
release next
finish next 0
await_marker cleaner entered
test "$(find "$tree/main/default" -name checked.act | wc -l)" -eq 2

AAK_LIMIT=250ms start blocked-build "$p" --profile dev check
finish blocked-build 1 "$project_lock"
grep -Fq 'context deadline exceeded' "$work/blocked-build.log"
gate after-clean
AAK_GATE=$work/after-clean start after-clean "$p" check
await_lock_fd after-clean "$project_lock"
test ! -e "$work/after-clean/entered"
ids=$(stat -c '%d:%i' "$project_lock" "$combo_lock")
release cleaner
finish cleaner 0
await_marker after-clean entered
test "$(stat -c '%d:%i' "$project_lock" "$combo_lock")" = "$ids"
test -z "$(find "$tree/main/default" -name checked.act -print -quit)"
test -n "$(find "$tree/main/dev" -name checked.act -print -quit)"
release after-clean
finish after-clean 0
echo 'Clean waited for the build, retained lock inodes and blocked subsequent builders until removal finished'

ACT_STD_CMDLINE=-Vconfig AAK_FAIL=1 start tool-fail "$p" check
finish tool-fail 1 'mock ACT failure'
ACT_STD_CMDLINE=-Vconfig start after-fail "$p" check
finish after-fail 0

# Keep a tool alive during cancellation to probe the locks while Make and the
# tool group are being stopped. The supervisor must reap the tool before return.
gate canceled
ACT_STD_CMDLINE=-Wall AAK_GATE=$work/canceled AAK_HOLD_TERM=1 start canceled "$p" check
await_marker canceled entered
tool_pid=$(cat "$work/canceled/tool.pid")
kill -TERM "${jobs[canceled]}"
await_marker canceled term
AAK_LIMIT=250ms start shutdown-probe "$p" clean
finish shutdown-probe 1 "$project_lock"
finish canceled 1 'context canceled'
test ! -e "/proc/$tool_pid"

# SIGKILL prevents the CLI from running defers or supervising Make. The
# inherited descriptors must still protect the live tool until it finishes.
gate orphan
ACT_STD_CMDLINE=-Wquiet AAK_GATE=$work/orphan start orphan "$p" check
await_marker orphan entered
kill -KILL "${jobs[orphan]}"
finish orphan 137
AAK_LIMIT=250ms start orphan-probe "$p" clean
finish orphan-probe 1 "$project_lock"
release orphan
start recovered "$p" --design main --profile default clean
finish recovered 0
echo 'Lock waiting honored deadlines and cancellation, while tool failure, supervised termination and CLI SIGKILL allowed recovery'

legacy=$p/build/aak
mkdir -p "$tree/main/old-prof" "$tree/main/dev" "$tree/retired/old-prof" "$legacy" "$p/build/unrelated"
touch "$tree/main/old-prof/product" "$tree/retired/old-prof/product" "$legacy/keep" "$p/build/unrelated/keep"
start profile-only "$p" --profile dev clean
finish profile-only 2 'requires --design'
start invalid-scope "$p" --design ../unrelated clean
finish invalid-scope 2 'invalid design name'
start historical-combo "$p" --design main --profile old-prof clean
finish historical-combo 0
test ! -e "$tree/main/old-prof"
test -d "$tree/main/dev"

ln -s "$other/build/aak-toml" "$tree/main/outside"
start historical-design "$p" --design main clean
finish historical-design 0
test ! -e "$tree/main"
test -d "$tree/retired/old-prof"
test -n "$(find "$other/build/aak-toml" -name checked.act -print -quit)"

ln -s "$other/build/aak-toml" "$tree/linked"
start linked-design "$p" --design linked clean
finish linked-design 1 'must be a real directory'
ln -s "$other/build/aak-toml" "$tree/retired/linked-profile"
start linked-profile "$p" --design retired --profile linked-profile clean
finish linked-profile 1 'must be a real directory'
touch "$tree/not-directory"
start non-dir "$p" --design not-directory clean
finish non-dir 1 'must be a real directory'

mv "$tree" "$tree.saved"
ln -s "$other/build/aak-toml" "$tree"
start linked-tree "$p" clean
finish linked-tree 1 'must be a real directory'
unlink "$tree"
mv "$tree.saved" "$tree"

mv "$p/build" "$p/build.saved"
ln -s "$other/build" "$p/build"
start linked-parent "$p" clean
finish linked-parent 1 'must be a real directory'
unlink "$p/build"
mv "$p/build.saved" "$p/build"

mv "$project_lock" "$project_lock.saved"
ln -s "$other/.aak-locks/project.lock" "$project_lock"
start linked-lock "$p" clean
finish linked-lock 1 'open lock'
unlink "$project_lock"
mv "$project_lock.saved" "$project_lock"

mv "$combo_lock" "$combo_lock.saved"
ln "$other/.aak-locks/combinations/main/default" "$combo_lock"
start linked-combination "$p" check
finish linked-combination 1 'regular file with one link'
unlink "$combo_lock"
mv "$combo_lock.saved" "$combo_lock"

start full "$p" clean
finish full 0
test ! -e "$tree"
test -f "$legacy/keep"
test -f "$p/build/unrelated/keep"
test -f "$p/design.act"
test -f "$p/aak.toml"
test -n "$(find "$other/build/aak-toml" -name checked.act -print -quit)"
test "$(stat -c '%d:%i' "$project_lock" "$combo_lock")" = "$ids"
start empty "$p" --design retired --profile disappeared clean
finish empty 0

start before-legacy "$p" check
finish before-legacy 0
original=("$tree"/main/default/*/checked.act)
test "${#original[@]}" -eq 1
original_stat=$(stat -c '%i %y' "${original[0]}")
cp -- "$p/aak.toml" "$p/original.toml"
printf '\n[defaults]\nact_flags = ["-Vconfig"]\n' >> "$p/aak.toml"
start changed-config "$p" check
finish changed-config 0
test "$(find "$tree/main/default" -name checked.act | wc -l)" -eq 2
mv -- "$p/original.toml" "$p/aak.toml"
AAK_FAIL=1 start restored-config "$p" check
finish restored-config 0
test "$(stat -c '%i %y' "${original[0]}")" = "$original_stat"
echo 'Changing an effective TOML tool argument created a new fingerprint and restoring it reused the original product'

mv "$p/aak.toml" "$p/aak.toml.saved"
printf '# old project configuration\n' > "$p/aak.config.mk"
checksum=$(sha256sum "$p/aak.config.mk")
start legacy-project "$p" check
finish legacy-project 2 'no longer supported'
grep -Fq 'Migrating from aak.config.mk' "$work/legacy-project.log"
test "$(sha256sum "$p/aak.config.mk")" = "$checksum"
test -f "$p/aak.toml.saved"
test ! -e "$p/aak.toml"
test -f "$legacy/keep"
test -n "$(find "$tree" -name checked.act -print -quit)"
test -f "$p/build/unrelated/keep"
mv "$p/aak.toml.saved" "$p/aak.toml"
start conflicting-config "$p" check
finish conflicting-config 2 'conflicts with'
test -f "$p/aak.config.mk"
test "$(sha256sum "$p/aak.config.mk")" = "$checksum"
echo 'Old aak.config.mk projects were rejected with migration guidance and no files were changed'
