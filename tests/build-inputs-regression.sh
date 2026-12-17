#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
work=$(mktemp -d /tmp/aak-build-inputs.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -c 0
ulimit -f 1024
unset ACT_STD_CMDLINE ACT_TECH CAD_HOME MAKEFLAGS MAKEOVERRIDES MAKEFILES
export ACT_PATH=$work/first:$work/second
mkdir first second src tech
cp "$ACT_HOME"/conf/sky130l/{global,prs2net}.conf tech/
echo 'import "leaf.act";' > src/main.act
echo 'defproc main(bool? a; bool! b) { prs { a -> b- ~a -> b+ } }' > second/leaf.act
touch imports.stamp
cat > aak.toml <<EOF
schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "prs"
netlist_tech = "$work/tech"
config_deps = ["imports.stamp"]
EOF

build() {
    if ! timeout -k 1s 20s "$work/aak" --timeout 20s netlist >make.log 2>&1; then
        tail -c 2048 make.log >&2
        return 1
    fi
    net=$(tail -1 make.log)
    deps=${net%/*}/source.d
    test -s "$net"
}

build
initial=$net
cp "$net" before.sp
flat=${net%/*}/prs-flat.act
snapshot=$(stat -c '%i %y' "$deps" "$flat")
sed -i -E 's/^int std_p_width .*/int std_p_width 20/' tech/prs2net.conf
build
test "$net" = "$initial"
test "$(stat -c '%i %y' "$deps" "$flat")" = "$snapshot"
if cmp -s before.sp "$net"; then
    echo "external technology edit did not change the netlist" >&2
    exit 1
fi
timeout -k 1s 15s "$ACT_HOME/bin/prs2net" -T"$work/tech" -ref=0 -p main -o fresh.sp "$work/src/main.act"
cmp fresh.sp "$net"
echo 'External technology edit matched fresh prs2net output and reused PRS'

export ACT_TECH=sky130l
build
test "$net" != "$initial"
grep -Fq '/conf/sky130l/' "$deps"
unset ACT_TECH
export CAD_HOME=$work/cad
mkdir -p cad/conf/generic
cp "$ACT_HOME"/conf/generic/{global,prs2net}.conf cad/conf/generic/
build
test "$net" != "$initial"
grep -Fq "$CAD_HOME/conf/generic/" "$deps"
unset CAD_HOME
echo 'ACT_TECH and CAD_HOME selected distinct configuration dependencies'

build
test "$net" = "$initial"
grep -Fq "$work/second/leaf.act" "$deps"
sleep 1
sed 's/bool? a/bool? x/g;s/a ->/x ->/g' second/leaf.act > first/leaf.act
touch imports.stamp
build
grep -Fq "$work/first/leaf.act" "$deps"
grep -Fq '.subckt main x b' "$net"
previous=$(stat -c '%i %y' "$flat")
sleep 1
sed -i 's/bool? x/bool? y/g;s/x ->/y ->/g' first/leaf.act
build
test "$(stat -c '%i %y' "$flat")" != "$previous"
grep -Fq '.subckt main y b' "$net"
echo 'Import stamp selected a new higher-priority file, then adepend tracked edits'
