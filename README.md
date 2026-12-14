# AAK (Absense's ACT Kit)

An independently maintained GNU Make-based project template for ACT.

## Quick start

Use Linux, GNU Make 4.3 or newer, and an installed ACT toolchain. Set
`ACT_HOME` to your ACT installation directory. [ACT installation guide](https://avlsi.csl.yale.edu/act/doku.php?id=install)

~~~sh
export ACT_HOME=/path/to/act-install
make -f Makefile.aak doctor
make -f Makefile.aak -j4 check test
~~~

The example reports `main_test: PASS` and `main_prs_test: PASS` after the CHP
and synthesized PRS simulations. Run `make -f Makefile.aak help` for the
available targets.

## Your design

Set `SOURCE`, `TOP`, and `FLOW` in `aak.config.mk`. Use ACT imports to connect
source files. Place tests in `tests/`, name them `<name>_test.act`, and give
each test a top-level process matching the filename stem. Call
`log("ACT_TEST_PASS")` after checking the expected results. PRS tests use
`<name>_prs_test.act` and can import the selected implementation through
`aak_dut.act`.

To export a SPICE netlist, specify an installed ACT technology name or the
absolute path to its ACT configuration directory.

~~~sh
make -f Makefile.aak netlist NETLIST_TECH=sky130l
~~~

Builds and simulation logs go under `build/aak/`. Remove them with
`make -f Makefile.aak clean`.

## Use from your own Makefile

Add a target that calls AAK from your project directory.

~~~makefile
.PHONY: aak-test
aak-test:
	$(MAKE) -f Makefile.aak test
~~~

## License

AAK is licensed under MIT. The ACT toolchain and its libraries are distributed
under their respective licenses. [License text](LICENSE)
