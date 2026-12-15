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

AAK writes build outputs and simulation logs to `build/aak/`. Run `aak clean` to
remove that directory. Both `build` and `build/aak` must be real directories if
present.

Make runs each `actsim` process through `timeout -k 2s`. The generated
`aak.config.mk` sets `SIM_TIMEOUT ?= 30s`. A value of `0` disables the timer.
The timer starts at simulation, so synthesis and the overall command can run
longer. Make writes simulator output directly to `sim.log` and prints the
entire log. Apply an external file size limit to the process tree and an
overall deadline when running bounded simulation experiments.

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

This project was developed with assistance from OpenAI Codex.

## License

AAK is available under the MIT License. [MIT license text](LICENSE)

The ACT toolchain and its libraries are subject to their respective upstream
licenses.
