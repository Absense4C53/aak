# AAK (\_Absense's ACT Kit)

An independently maintained ACT project tool with an embedded GNU Make backend.

## Quick start

AAK requires a Linux environment, GNU Make 4.3 or later, and the ACT toolchain.
Set `ACT_HOME` to the ACT installation directory. [ACT installation guide](https://avlsi.csl.yale.edu/act/doku.php?id=install)

The module declares Go 1.18 as a candidate minimum. Compatibility with
Go 1.18 has not been verified. The development toolchain is Go 1.26.11.
The following command builds for Linux amd64.

~~~sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /tmp/aak .
~~~

Put the resulting executable on `PATH` or invoke it by its absolute path.

~~~sh
export ACT_HOME=/path/to/act-install
aak --project-dir ./example init
aak --project-dir ./example doctor
aak --project-dir ./example check
aak --project-dir ./example test
aak --project-dir ./example test main_test
~~~

The example project includes a CHP test and a post-synthesis PRS test.
`aak --help` lists the commands and `aak --version` prints the embedded backend's
SHA-256 alongside the CLI version. The generated project needs only its ACT
files and `aak.config.mk`.

Pass `--project-dir DIR` before the command. Relative values resolve from the
caller's current directory, which is also the default project directory.
AAK runs Make in the resolved project root. For legacy projects, Make reads
`aak.config.mk` there and applies the existing project-relative path rules.
Use projects whose Make configuration you trust, since GNU Make evaluates
the file as code.

AAK releases the embedded rules under
`${XDG_CACHE_HOME:-$HOME/.cache}/aak/backend/<sha256>/Makefile.aak`.
Use absolute paths with ordinary filename characters for the project and cache
directories, and avoid whitespace, Make metacharacters, and colons in build
paths. To use another cache directory, set `XDG_CACHE_HOME`.

## Your design

Set `SOURCE`, `TOP`, and `FLOW` in `aak.config.mk`. Use ACT `import` statements
to load additional source files.

Put tests in `tests/` and name them `<name>_test.act`. Give each test's
top-level process the same name as the file, omitting the `.act` extension.
Call `log("ACT_TEST_PASS")` after checking the expected results. For PRS
tests, use `<name>_prs_test.act`. These tests can import `aak_dut.act` to
load the selected implementation.

To generate a SPICE netlist, set `NETLIST_TECH` to the name of an installed ACT
technology or the absolute path to an ACT technology configuration directory.

For example, set `NETLIST_TECH = sky130l` in `aak.config.mk` and run `aak netlist`.
With an absolute directory, each `netlist` invocation reruns `prs2net` because
`adepend` does not see its `-T` selection. Upstream products still use normal
incremental rules. If the technology also affects earlier stages, list those
external inputs in `CONFIG_DEPS`. Pin the directory contents and included
files to reproduce a build. AAK neither snapshots them nor assigns a new
output path for edits at the same location.

Legacy projects write build outputs and simulation logs to `build/aak/`.
Run `aak clean` to remove that directory. Both `build` and `build/aak` must be
real directories if present.

AAK prints one PASS line per successful test. On failure it reports the reason,
the run's own `sim.log` path and up to the last 4096 bytes of simulator output.
The log combines simulator stdout and stderr and is capped at 64 MiB
(67,108,864 bytes) per run. Use `--sim-log-limit BYTES` before the command to
set a different positive limit. An attempt to write past the limit fails the
test, including when the log already contains `ACT_TEST_PASS`. Logs from
separate runs have distinct paths. Use `aak clean` to remove accumulated runs
when no builds or tests are active.

`SIM_TIMEOUT` in `aak.config.mk` defaults to `30s` and covers each simulator
invocation. It uses GNU `timeout` duration syntax and sends KILL two seconds
after TERM if the simulator is still running. A value of `0` disables that
timer. The separate `--timeout DURATION` option starts before project and
configuration loading and covers the Make invocation, including dependency
work and synthesis. It defaults to `15m` for
`sim`, `sim-prs` and `test`. Other Make targets default to no deadline.
Pass the option before the command, using a Go duration such as `45s` or
`5m30s`. Set it to `0` to disable the overall deadline.
Configuration loading and test discovery use synchronous filesystem calls.
AAK checks the deadline after selection before acquiring locks or starting Make.

The CLI uses a Linux process group for each Make invocation. The simulation
timer runs in foreground mode within that group. On cancellation or a command
deadline the CLI sends TERM, allows up to 2.5 seconds for shutdown, then sends
KILL. The CLI also stops remaining group members on Make exit and reaps adopted
orphans. A simulator failure or log overflow stops the monitored simulator
through its timer, and remaining members of the group are collected at Make
exit. After observing child exit, the supervisor initially waits up to 250 ms
for output to drain. If a destination write is active or queued at that point,
the initial drain wait can extend to 3 seconds total, subject to the command
deadline. Process cleanup then has its own waits, including up to 250 ms for
output copying before the read ends close. A drain timeout fails the invocation.
An open pipe or a slow receiver can cause it. An arbitrary blocked destination
writer can keep the output-copy goroutine blocked after the supervisor returns.
A process that actively leaves the group (for example, with `setsid`) may
survive. The size limit applies to each captured `sim.log`. Build artifacts,
other tool-written files and accumulated logs across runs have their own disk
footprint.

### ACT configuration

List project configuration files in `ACT_CONFIGS` in include order. AAK uses
a single ACT configuration entry, with the project includes first and any
stage settings after them. Synthesis selects its local cache directory, and
simulation selects its default model and appends the PRS test harness to the
CHP type table. Move any `-cnf` arguments in tool flags or `ACT_STD_CMDLINE`
to `ACT_CONFIGS`.

Paths in `ACT_CONFIGS` and `CONFIG_DEPS` can be relative to the project root.
Use absolute paths for `include` directives inside the configuration files.
ACT resolves a relative include using its own search path, which can include
the working directory. AAK runs some tools from stage directories, so a
relative include that happens to resolve during dependency scanning can fail
in a later stage. List all nested include files in `CONFIG_DEPS` so editing
them invalidates dependent build artifacts. `CONFIG_DEPS` adds Make
prerequisites. ACT loads the files through the project's include directives.

The build fingerprint includes the Make values of `ACT_HOME`, `CAD_HOME` and
`ACT_TECH`, the Make origins of `CAD_HOME` and `ACT_TECH`, and the ordered
absolute project search path derived from `ACT_PATH`. It also includes the
embedded rules, build settings, metadata for selected tool executables and
for files under `ACT_HOME/conf`, `ACT_HOME/lib` and `ACT_HOME/act`, and the
contents of `ACT_HOME/actflow_git_rev` when present. The `CAD_HOME` value does
not cause a separate scan of its directory tree. Make tracks edits by
modification time for imports and configuration files reported by `adepend`.
Declare additional external files, including stage-specific CAD configuration,
in `CONFIG_DEPS`. Keep these settings and external libraries fixed for
reproducible builds.

Adding a file earlier in an unchanged search path can shadow a tracked file.
AAK does not scan search directories for new candidates. Run `aak clean`
after such changes, or create a stamp file, add `CONFIG_DEPS += imports.stamp`
to `aak.config.mk` and run `touch imports.stamp` whenever resolution can
change. Clean after restoring inputs with preserved timestamps.

Run `bash tests/build-inputs-regression.sh` with the generic and sky130l ACT
configurations installed to check these build inputs and netlist generation.

Run `bash tests/config-regression.sh` from the AAK checkout to verify configuration
loading and incremental rebuilds against your ACT installation.

## TOML builds and cleanup

Use `aak.toml` as the project configuration for `doctor`, `check`, `dflow`,
`synth` and `netlist`. Pass `--design` and `--profile` before the command to
select a combination. Keep one configuration file per project. See the
[configuration architecture](ARCHITECTURE.md#d2-工程对象与配置) for defaults.

TOML builds write to `build/aak-toml/<design>/<profile>/<fingerprint>/`.
`aak clean` removes the TOML build tree. `aak --design D clean` removes a
design's products. `aak --design D --profile P clean` removes one combination's
products. Names can refer to historical products, and a missing subtree is a
successful no-op. A profile requires an explicit design for cleanup.

Builds acquire a project shared lock, then the combination's exclusive lock.
Cleanup takes the project exclusive lock for every scope. The lock files live
in `.aak-locks/` in the resolved project root and survive cleanup. AAK holds
them through process shutdown and reaping. `--timeout` covers waiting and
execution. Cancellation while waiting leaves products untouched. Cancellation
during removal can leave part of the tree for a subsequent `clean` to remove.

## TOML inventories and test selection

~~~sh
aak list designs
aak --design cpu list profiles
aak --project-dir . --json list tests
~~~

Each list covers the entire project by default. Place `--design D` before
`list` to show only D, its enabled profiles or its tests. Unknown designs
are errors. Listing needs no ACT installation, Make, build products or
generated vectors. Both formats sort by name or full test ID.

Text columns are tab-separated. Designs show name and flow, profiles show
name, and tests show ID, design, model and fixed profile (`-` if unbound).
`--json` returns an object with `"version": 1` and one array, possibly empty.

| Array | Fields per item |
| --- | --- |
| `designs` | `name`, `flow` |
| `profiles` | `name`, `designs` (sorted enabling designs within the filter) |
| `tests` | `id`, `design`, `model`, optional `fixed_profile` (declared binding only) |

With one design, discovery defaults to `tests/*_test.act`. Explicit
`[[discovery]]` rules replace that default. Set `root` inside the project,
`design` for multi-design projects and optionally `recursive = true`.
Discovery skips links. IDs use project-relative paths without the leading
`tests/` or final `.act`. The filename stem supplies the top, and
`*_prs_test.act` selects PRS. Other matches use CHP. A `[tests."ID"]` entry
with the same design and source takes precedence over discovery.

- `test ID` uses the test's design and rejects conflicting bindings.
  `test` selects a design's tests. An explicit profile excludes tests
  fixed to a different profile.
- `test --all` takes no ID, `--design` or `--profile`. It selects each
  project test once. Fixed bindings take precedence. Unbound tests use
  the design's default profile or its sole enabled profile.
- `sim` uses the design's CHP `sim_test`, and `sim-prs` uses its PRS
  `prs_test`. Without a configured default, exactly one eligible test
  of the requested model is required.
- The entire selection must resolve before execution. Empty or ambiguous
  selections fail. Sets sort by design, effective profile and full ID,
  in that order. Execution is serial and stops on the first failure.

A registered test can specify `sim = "tests/run.sim"` for native simulator
commands. PRS tests use `dut = "import"` by default to load the selected DUT
through `aak_dut.act`. Use `dut = "ptype"` when the test takes the DUT as a
process type parameter. The generated wrapper imports the selected DUT so the
test can import its interface independently. Both TOML and legacy wrappers use
a fresh internal process name per run and expose the test under `bench` for
native simulator commands.

~~~toml
[tests."vectors/read"]
source = "tests/read_test.act"
sim = "tests/read.sim"
inputs = [
    { source = "generated/vector 0.txt", target = "_infile_.0" },
    { source = "generated/expected.txt", target = "expected/output.txt" },
]
~~~

Generate or update the input files before invoking AAK. Each run copies the
listed files into its own directory under the combination's build fingerprint
and test ID. Targets are literal relative paths and may contain spaces or
subdirectories. A staging failure stops the test before simulation. Completed
and failed runs have separate directories, with `sim.log` created when the
simulator starts. Input and simulator command changes reuse existing synthesis
products. The whole test command, including lock waits, shares one `--timeout`
budget.

## Development verification

From the AAK checkout on Linux or WSL, point `ACT_HOME` at an installed ACT
toolchain using its absolute path.

~~~sh
ACT_HOME=/opt/act bash tests/verify.sh
~~~

Use a local Go toolchain with cgo and a C compiler for the race detector, Bash,
GNU Make 4.3 or later, and GNU coreutils. The ACT integration regressions need
`adepend`, `actflat`, `actsim`, `synth2` with its ABC synthesis backend,
`dflowmap`, and `prs2net`, with the `generic` and `sky130l` configurations installed under
`ACT_HOME/conf`.

The script uses `GOTOOLCHAIN=local` and runs Go race tests, `go vet`,
simulator-limit, TOML lock and cleanup, and TOML test execution regressions
with stub tools. It also runs configuration, PRS incremental, build-input,
TOML build and TOML test execution regressions against the installed ACT tools.
Each shell regression retains its own time and file size limits. The script
reports each result and exits nonzero if any check fails.

## Use AAK with an existing Makefile

Add this target to your project's Makefile.

~~~makefile
.PHONY: aak-test
aak-test:
	aak --project-dir "$(CURDIR)" test
~~~

## Acknowledgments

This project was developed with assistance from the ChatGPT and DeepSeek families.

## License

AAK is available under the MIT License. [MIT license text](LICENSE)

The ACT toolchain and its libraries are subject to their respective upstream
licenses.
