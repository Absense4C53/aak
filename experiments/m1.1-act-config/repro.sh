#!/usr/bin/env bash
set -euo pipefail

case ${1-} in
  tools|deps) ;;
  *) printf 'Usage: bash %s {tools|deps}\n' "$0" >&2; exit 2 ;;
esac

experiment=$(cd -- "$(dirname -- "$0")" && pwd -P)
repo=$(cd -- "$experiment/../.." && pwd -P)
work=$(mktemp -d /tmp/aak-m11-repro.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"
ulimit -c 0
unset ACT_STD_CMDLINE ACT_PATH ACT_TECH CAD_HOME

probe() {
  local tool=$1 label=$2 dir=$3 source=$4 top=$5 status=0
  shift 5
  local args=("$source" "$top")
  if [[ $tool == synth2 ]]; then
    args=(-F checkchp -p "$top" "$source")
  fi
  (cd -- "$dir" && timeout -k 1s 5s "$tool" -Vconfig "$@" "${args[@]}") \
    < "$work/commands" > "$work/probe.log" 2>&1 || status=$?
  printf '\n%s | %s | %s | exit %s\n' "$tool" "$label" "$top" "$status"
  sed -nE '/Read configuration file:|M11_|FATAL:|ERROR:|identifier|substituting/p' "$work/probe.log"
}

if [[ $1 == tools ]]; then
  ulimit -f 128
  cp -- "$experiment"/fixtures/* .
  printf '%s\n' cycle quit > commands
  printf 'include "%s/a.conf"\ninclude "%s/b.conf"\n' "$work" "$work" > ab.conf
  printf 'include "%s/b.conf"\ninclude "%s/a.conf"\n' "$work" "$work" > ba.conf
  printf 'include "%s/a.conf"\nstring_table act.dev_flavors "flavb"\n' "$work" > replace.conf
  printf 'include "%s/a.conf"\nstring_tablex act.dev_flavors "flavb"\n' "$work" > append.conf
  mkdir -p cfg run
  printf 'include "%s/ab.conf"\n' "$work" > cfg/nested.conf
  printf 'include "a.conf"\n' > cfg/relative.conf
  cp -- a.conf cfg/a.conf
  cp -- b.conf run/a.conf
  printf 'int act.max_loop_iterations 8\ninclude "%s/a.conf"\n' "$work" > late.conf

  for tool in actsim synth2; do
    probe "$tool" default . loop.act loop_large
    probe "$tool" A . loop.act loop_small -cnf=a.conf
    probe "$tool" B . loop.act loop_small -cnf=b.conf
    probe "$tool" B-limit . loop.act loop_large -cnf=b.conf
    probe "$tool" A-then-B . loop.act loop_small -cnf=a.conf -cnf=b.conf
    probe "$tool" B-then-A . loop.act loop_small -cnf=b.conf -cnf=a.conf
    probe "$tool" include-AB . loop.act loop_small -cnf=ab.conf
    probe "$tool" include-BA . loop.act loop_small -cnf=ba.conf
    probe "$tool" include-AB . alpha.act alpha -cnf=ab.conf
    probe "$tool" only-B . alpha.act alpha -cnf=b.conf
    for config in replace append; do
      probe "$tool" "$config" . alpha.act alpha "-cnf=$config.conf"
      probe "$tool" "$config" . beta.act beta "-cnf=$config.conf"
    done
    probe "$tool" relative-cwd run "$work/loop.act" loop_small "-cnf=$work/cfg/relative.conf"
    rm -- run/a.conf
    ACT_PATH="$work/cfg" probe "$tool" relative-parent-and-ACT_PATH run "$work/loop.act" loop_small "-cnf=$work/cfg/relative.conf"
    cp -- b.conf run/a.conf
    probe "$tool" absolute-nested run "$work/loop.act" loop_small "-cnf=$work/cfg/nested.conf"
    probe "$tool" late-include . loop.act loop_small -cnf=late.conf
    ACT_STD_CMDLINE=-cnf=a.conf probe "$tool" env-A . loop.act loop_small
    ACT_STD_CMDLINE=-cnf=a.conf probe "$tool" env-A-arg-B . loop.act loop_small -cnf=b.conf
    ACT_STD_CMDLINE=-cnf=b.conf probe "$tool" env-B-arg-A . loop.act loop_small -cnf=a.conf
  done

  printf 'include "%s/model-base.conf"\nstring_table level.types.chp "model<>" "bb<>"\n' "$work" > model-replace.conf
  printf 'include "%s/model-base.conf"\nstring_tablex level.types.chp "bb<>"\n' "$work" > model-append.conf
  printf 'include "%s/model-base.conf"\nstring level.default "chp"\n' "$work" > model-scalar.conf
  for config in base replace append scalar; do
    probe actsim "model-$config" . model.act model "-cnf=model-$config.conf"
  done
  exit
fi

make_case() {
    local label=$1 expected=$2 status=0
    shift 2
    # Run every requested command through the TOML CLI. The expected status is
    # checked for each command in this historical reproduction.
    local command
    for command in "$@"; do
        local -a argv
        read -r -a argv <<< "$command"
        status=0
        timeout -k 1s 20s "$work/aak" --timeout 20s "${argv[@]}" > aak.log 2>&1 || status=$?
        if [[ $status != "$expected" ]]; then break; fi
    done
    printf '\n%s | exit %s\n' "$label" "$status"
    awk '/loop iterations exceeded|: PASS/ { print }' aak.log
    find build/aak-toml \( -name source.d -o -name checked.act -o -name current \) \
        -printf '%P %T@ %l\n' | LC_ALL=C sort
    if [[ $status != "$expected" ]]; then
        tail -12 aak.log >&2
        return 1
    fi
}

write_config() {
    local deps=$1
    cat > aak.toml <<EOF
schema_version = 1

[defaults]
act_configs = ["cfg/entry.conf"]
config_deps = [$deps]

[designs.main]
profiles = ["default", "decomp"]
default_profile = "default"
sim_timeout = "4s"

[profiles.decomp]
synth_mode = "decomp"
EOF
}

(cd -- "$repo" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -o "$work/aak" .)
ulimit -f 128
mkdir -p src tests cfg
cp -- "$repo/example/tests/main_test.act" tests/
sed '/    int<4> value;/i\    pint i; i=0;\n    *[ i < 3 -> i=i+1; ]' "$repo/example/src/main.act" > src/main.act
printf 'include "%s/cfg/mid.conf"\n' "$work" > cfg/entry.conf
printf 'include "%s/cfg/leaf.conf"\n' "$work" > cfg/mid.conf
cp -- "$experiment/fixtures/b.conf" cfg/leaf.conf
config_deps=
write_config "$config_deps"
make_case initial 0 check synth sim
find build/aak-toml -name source.d -exec sed -n '1p' {} \;

printf 'int act.max_loop_iterations 1\n' > cfg/leaf.conf
make_case leaf-only 0 check synth
make_case leaf-only-sim 1 sim
touch cfg/entry.conf
make_case entry-touched 1 check
make_case restrictive-check 1 check
make_case restrictive-decomp 1 '--profile decomp synth'

cp -- "$experiment/fixtures/b.conf" cfg/leaf.conf
config_deps='"cfg/mid.conf", "cfg/leaf.conf"'
write_config "$config_deps"
make_case explicit-initial 0 check synth sim
printf 'int act.max_loop_iterations 9\n' > cfg/leaf.conf
make_case explicit-leaf-edit 0 check synth sim
make_case explicit-no-change 0 check synth sim
