#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-toml-act.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
export XDG_CACHE_HOME=$work/cache
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -c 0
ulimit -f 2048

aak() {
    "$work/aak" --timeout 20s "$@" > "$work/aak.out" 2> "$work/aak.err"
}

build() {
    if ! aak "$@"; then
        tail -c 4096 "$work/aak.out" "$work/aak.err" >&2
        return 1
    fi
}

expect_error() {
    local want=$1 message=$2 status=0
    shift 2
    aak "$@" || status=$?
    if [[ $status != "$want" ]] || ! grep -Fq -- "$message" "$work/aak.err"; then
        printf 'Expected exit %s and %s from %s (got %s)\n' "$want" "$message" "$*" "$status" >&2
        tail -c 4096 "$work/aak.out" "$work/aak.err" >&2
        return 1
    fi
}

mkdir -p single/src
cp "$repo/example/src/main.act" single/src/
printf 'schema_version = 1\n' > single/aak.toml
build --project-dir single doctor
build --project-dir single check
build --project-dir single synth
single_prs=$(tail -1 "$work/aak.out")
test -s "$single_prs"
[[ $single_prs == "$work"/single/build/aak-toml/main/default/*/ring/current/design.act ]]
test ! -e single/build/aak
expect_error 2 'dflow requires flow' --project-dir single dflow
expect_error 2 'set netlist_tech' --project-dir single netlist
echo 'Real ACT verified implicit main/default and CHP synthesis'

mkdir -p multi/src multi/cfg
cd multi
sed '/    int<4> value;/i\    pint i; i=0;\n    *[ i < 3 -> i=i+1; ]' "$repo/example/src/main.act" > src/main.act
cat > src/pipe.act <<'EOF'
defproc pipe(chan?(int<4>) L; chan!(int<4>) R) {
    dataflow { L ^ 3 -> R }
}
EOF
cat > src/native.act <<'EOF'
defproc inv(bool? a; bool! b) {
    prs { a -> b- ~a -> b+ }
}
EOF
printf 'int act.max_loop_iterations 1\n' > cfg/first.conf
printf 'include "%s/cfg/leaf.conf"\n' "$PWD" > cfg/entry.conf
printf 'int act.max_loop_iterations 8\n' > cfg/leaf.conf
touch cfg/recheck.stamp
cat > aak.toml <<'EOF'
schema_version = 1

[defaults]
act_configs = ["cfg/first.conf", "cfg/entry.conf"]
config_deps = ["cfg/leaf.conf", "cfg/recheck.stamp"]

[designs.logic]
profiles = ["default", "split"]

[designs.pipe]
source = "src/pipe.act"
top = "pipe"
flow = "dataflow"
act_configs = []
config_deps = []

[designs.native]
source = "src/native.act"
top = "inv"
flow = "prs"
netlist_tech = "sky130l"

[profiles.split]
synth_mode = "decomp"
EOF

expect_error 2 'ambiguous design (choose from logic, native, pipe)' check
expect_error 2 'ambiguous profile (choose from default, split)' --design logic check
build --design logic --profile default check
build --design logic --profile default synth
ring_prs=$(tail -1 "$work/aak.out")
ring=${ring_prs%/ring/current/design.act}
build --design logic --profile split check
build --design logic --profile split synth
split_prs=$(tail -1 "$work/aak.out")
split=${split_prs%/ring/current/design.act}
[[ $ring == "$PWD"/build/aak-toml/logic/default/* ]]
[[ $split == "$PWD"/build/aak-toml/logic/split/* ]]
test -s "$ring_prs"
test -s "$split_prs"
test -s "$split/decomp/current/design.act"
test ! -e "$ring/decomp"
printf 'include "%s/cfg/first.conf"\ninclude "%s/cfg/entry.conf"\n' "$PWD" "$PWD" > expected.conf
cmp expected.conf "$ring/project.conf"
head -n 2 "$split/decomp/current/local.conf" | cmp expected.conf -
head -n 2 "$split/ring/current/local.conf" | cmp expected.conf -
echo 'Real ACT verified design and profile selection, ordered ACT configs, and ring/decomp isolation'

build --design pipe check
build --design pipe dflow
mapped=(build/aak-toml/pipe/default/*/dflow/current/map/pipe_chp.act)
test "${#mapped[@]}" -eq 1
test -s "${mapped[0]}"
test ! -e "${mapped[0]%/dflow/current/map/pipe_chp.act}/project.conf"
build --design pipe synth
test -s "$(tail -1 "$work/aak.out")"
build --design native synth
test "$(tail -1 "$work/aak.out")" = "$PWD/src/native.act"
build --design native netlist
net=$(tail -1 "$work/aak.out")
[[ $net == "$PWD"/build/aak-toml/native/default/*/design.sp ]]
grep -Fq '.subckt inv a b' "$net"
test -s "${net%/*}/prs-flat.act"
test ! -e "${net%/*}/ring"
echo 'Real ACT verified Dataflow mapping, native PRS validation, SPICE and separate design products'

snapshot() {
    stat -c '%i %y' "$ring/source.d" "$ring/checked.act" "$ring_prs"
    readlink -- "$ring/ring/current"
}

snapshot > before
stat -c '%i %y' "$split_prs" > split.before
sed -i '1a default_design = "logic"\n[tests.example_test]\ndesign = "logic"\nsource = "tests/not_built.act"' aak.toml
sed -i '/^\[designs.logic\]/a default_profile = "default"\nsim_timeout = "42s"' aak.toml
mkdir "$work/alternate-tmp"
TMPDIR="$work/alternate-tmp" XDG_CACHE_HOME="$work/alternate-cache" build check
TMPDIR="$work/alternate-tmp" XDG_CACHE_HOME="$work/alternate-cache" build synth
test "$(tail -1 "$work/aak.out")" = "$ring_prs"
snapshot > after
cmp before after

touch cfg/recheck.stamp
build check
build synth
snapshot > after
paste before after | awk -F '\t' '$1 == $2 { exit 1 }'
cp after before
printf 'int act.max_loop_iterations 1\n' > cfg/leaf.conf
expect_error 1 'loop iterations exceeded limit (1)' check
printf 'int act.max_loop_iterations 9\n' > cfg/leaf.conf
build check
build synth
test "$(tail -1 "$work/aak.out")" = "$ring_prs"
snapshot > after
paste before after | awk -F '\t' '$1 == $2 { exit 1 }'
stat -c '%i %y' "$split_prs" | cmp split.before -
build check
build synth
snapshot | cmp after -
echo 'Real ACT verified incremental reuse across equivalent TOML edits and rebuilds from CONFIG_DEPS'
