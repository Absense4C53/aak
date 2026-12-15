# AAK (\_Absense's ACT Kit)

An independently maintained GNU Make-based project template for ACT.

## Quick start

AAK requires a Linux environment, GNU Make 4.3 or later, and the ACT toolchain.
Set `ACT_HOME` to the ACT installation directory. [ACT installation guide](https://avlsi.csl.yale.edu/act/doku.php?id=install)

~~~sh
export ACT_HOME=/path/to/act-install
make -f Makefile.aak doctor
make -f Makefile.aak -j4 check test
~~~

The example runs a CHP test and a post-synthesis PRS test. A successful run
prints `main_test: PASS` and `main_prs_test: PASS`. Use `make -f Makefile.aak help`
to list the available targets.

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

~~~sh
make -f Makefile.aak netlist NETLIST_TECH=sky130l
~~~

AAK writes build outputs and simulation logs to `build/aak/`. Run
`make -f Makefile.aak clean` to remove that directory.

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
	$(MAKE) -f Makefile.aak test
~~~

## Acknowledgments

This project was developed with assistance from OpenAI Codex.

## License

AAK is available under the MIT License. [MIT license text](LICENSE)

The ACT toolchain and its libraries are subject to their respective upstream
licenses.
