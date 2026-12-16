# AAK (\_Absense's ACT Kit)

An independently maintained ACT project tool with an embedded GNU Make backend.

## Quick start

AAK requires a Linux environment, GNU Make 4.3 or later, and the ACT toolchain.
Set `ACT_HOME` to the ACT installation directory. [ACT installation guide](https://avlsi.csl.yale.edu/act/doku.php?id=install)

The module declares Go 1.17 based on its language and standard library usage.
Go 1.26.11 has been tested. The following command builds for Linux amd64.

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
AAK runs Make in the resolved project root. Make reads `aak.config.mk` there
and applies the existing project-relative path rules. Use projects whose
Make configuration you trust, since GNU Make evaluates the file as code.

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

AAK writes build outputs and simulation logs to `build/aak/`. Run `aak clean` to
remove that directory. Both `build` and `build/aak` must be real directories if
present.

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
timer. The separate `--timeout DURATION` option covers the Make invocation,
including dependency work and synthesis. It defaults to `15m` for
`sim`, `sim-prs` and `test`. Other Make targets default to no deadline.
Pass the option before the command, using a Go duration such as `45s` or
`5m30s`. Set it to `0` to disable the overall deadline.

The CLI uses a Linux process group for each Make invocation. The simulation
timer runs in foreground mode within that group. On cancellation or a command
deadline the CLI sends TERM, allows up to 2.5 seconds for shutdown, then sends
KILL. The CLI also stops remaining group members on Make exit and reaps adopted
orphans. A simulator failure or log overflow stops the monitored simulator
through its timer, and remaining members of the group are collected at Make
exit. After child exit the supervisor allows 250 ms for output to drain.
If a destination write is pending at that point, it allows up to 3 seconds
total for draining, subject to the command deadline. A drain timeout fails
the invocation. An open pipe or a slow receiver can cause it. The supervisor
cannot interrupt an arbitrary blocked writer. A process that
actively leaves the group (for example, with `setsid`) may survive. The size
limit applies to each captured `sim.log`. Build artifacts, other tool-written
files and accumulated logs across runs have their own disk footprint.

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

AAK separates builds by `ACT_HOME`, `CAD_HOME`, `ACT_TECH` and the ordered
project search path derived from `ACT_PATH`. Keep these settings and external
libraries fixed for reproducible builds. Make tracks edits by modification
time for imports and configuration files reported by `adepend`. Declare
additional external files, including stage-specific CAD configuration, in
`CONFIG_DEPS`.

Adding a file earlier in an unchanged search path can shadow a tracked file.
AAK does not scan search directories for new candidates. Run `aak clean`
after such changes, or create a stamp file, add `CONFIG_DEPS += imports.stamp`
to `aak.config.mk` and run `touch imports.stamp` whenever resolution can
change. Clean after restoring inputs with preserved timestamps.

Run `bash tests/build-inputs-regression.sh` with the generic and sky130l ACT
configurations installed to check these build inputs and netlist generation.

Run `bash tests/config-regression.sh` from the AAK checkout to verify configuration
loading and incremental rebuilds against your ACT installation.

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
