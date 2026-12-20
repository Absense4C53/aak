# AAK (\_Absense's ACT Kit)

AAK is an independently maintained command-line tool for ACT projects. A project
is described by one `aak.toml` file. AAK uses GNU Make as an internal build
backend and the installed ACT tools for compilation, synthesis and simulation;
projects do not contain or maintain AAK's Make rules.

## Using a prebuilt binary

The initial release targets Linux amd64. On Windows, use a Linux environment
under WSL. The archive contains `aak`, `README.md`, [LICENSE](LICENSE) and
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) in a single directory. Put the
executable on `PATH` or invoke it by absolute path. No installation script or
installer is provided.

Running AAK requires no Go installation or AAK source checkout. You can run
`aak --version`, `aak init` and `aak list designs` without Make or ACT. For ACT builds
and simulations, provide:

- GNU Make 4.3 or newer, a POSIX shell, GNU coreutils including `timeout`,
  GNU `find`, `grep`, `sed` and `awk`;
- an installed ACT toolchain with `adepend`, `actflat`, `actsim`, `synth2`,
  `dflowmap` and `prs2net` as needed by the selected flow and operations.

Point `ACT_HOME` at the absolute path of the ACT installation. AAK adds
`$ACT_HOME/bin` to the tool search path used by its Make backend:

~~~sh
export ACT_HOME=/path/to/act-install
~~~

Project directories, `ACT_HOME`, the AAK cache directory and other build paths
must use ordinary ASCII filename characters (`A-Z a-z 0-9 _ . / + @ ~ -`) and
must be absolute where a path is required. Avoid whitespace, Make
metacharacters and colons in those paths. AAK caches its embedded rules at
`${XDG_CACHE_HOME:-$HOME/.cache}/aak/backend/<sha256>/Makefile.aak`; set
`XDG_CACHE_HOME` to choose another cache root. `aak --version` prints the CLI
version and the embedded backend's SHA-256.

## Quick start

Create and inspect a new project:

~~~sh
aak --project-dir ./my-project init
cd my-project
aak doctor
aak check
aak synth
aak sim
aak sim-prs
aak test --all
~~~

`aak init` creates this minimal project:

~~~text
.gitignore
aak.toml
src/main.act
tests/main_test.act
tests/main_prs_test.act
~~~

The design in `src/main.act` is a small CHP circuit. `tests/main_test.act` is a
CHP test, and `tests/main_prs_test.act` is a post-synthesis PRS test. The
generated `aak.toml` registers both tests and selects `dut = "ptype"` for the
PRS template. `aak check` elaborates the design, `aak synth` synthesizes it to
PRS, `aak sim` runs the CHP test, `aak sim-prs` runs the PRS test, and
`aak test --all` runs all registered tests. `aak synth` prints the path of the
main synthesized product.

`init` refuses to overwrite any file it would generate, requires `src` and
`tests` to be real directories when they already exist, and validates the
project path before creating anything. It creates only the files listed above;
there is no generated Makefile or legacy configuration file.

Pass `--project-dir DIR` before the command. Relative values resolve from the
caller's current directory, which is also the default project directory. AAK
runs Make in the resolved project root and resolves configuration paths from
that root.

## Project configuration

`aak.toml` lives in the project root and is the only supported project
configuration entry. `schema_version = 1` is required. Unknown fields, duplicate
keys and invalid references are errors, and diagnostics identify the config
file, field and related object.

The generated configuration is a complete example of explicit design and test
registration:

~~~toml
# AAK project configuration. See the AAK README for the field reference.
schema_version = 1

[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
sim_test = "main_test"
prs_test = "main_prs_test"

[tests.main_test]
design = "main"
source = "tests/main_test.act"

[tests.main_prs_test]
design = "main"
source = "tests/main_prs_test.act"
dut = "ptype"
~~~

### Top-level objects

| Object | Purpose |
| --- | --- |
| `schema_version` | Required integer; must be `1`. |
| `default_design` | Optional default Design name. Without it, the sole Design is used; multiple Designs make the selection ambiguous. |
| `defaults` | Project-wide option defaults. |
| `designs` | Table of Design definitions, keyed by Design name. |
| `profiles` | Table of Profile definitions, keyed by Profile name. `default` is built in and cannot be declared. |
| `tests` | Table of test registrations, keyed by test ID. |
| `discovery` | Optional array of test discovery rules (`[[discovery]]`). |

Design and Profile names are single ASCII segments matching
`[A-Za-z_][A-Za-z0-9_-]*`. Test IDs are one or more such segments joined by
`/`; they are unique and matched case-sensitively. Quote a test ID containing
`/` in TOML, for example `[tests."cpu/vector"]`.

### Design, Profile and test fields

A Design accepts:

| Field | Meaning |
| --- | --- |
| `source` | ACT entry source file. Default `src/main.act`. Additional sources are loaded by ACT `import` statements. |
| `top` | Top-level ACT process. Default `main`. |
| `flow` | `chp`, `dataflow` or `prs`. Default `chp`. |
| `profiles` | List of enabled Profile names. Default `["default"]`. |
| `default_profile` | Optional Profile used when none is selected. Must be enabled by the Design. |
| `sim_test` | Optional default CHP test ID for this Design. |
| `prs_test` | Optional default PRS test ID for this Design. |

A Profile contains the same build and simulation options as a Design's options
(listed below). A Design also accepts those options directly. `defaults` accepts
the same option table.

A test is registered with `[tests."ID"]`:

| Field | Meaning |
| --- | --- |
| `source` | Required ACT test source file. |
| `design` | Owning Design. It may be omitted only when the project has exactly one Design. |
| `top` | Test top-level process. Default is the source filename without `.act`. The ACT top-level process should use this name. |
| `model` | `chp` or `prs`. Default is `prs` for a source ending in `_prs_test.act`, otherwise `chp`. |
| `profile` | Optional fixed Profile for this test. It must be enabled by the owning Design. |
| `dut` | PRS DUT binding: `import` (default) or `ptype`. Use `ptype` when the test takes the DUT as a process type template parameter. |
| `sim` | Optional native `.sim` command file passed to `actsim`. Without it AAK generates default simulator commands. |
| `inputs` | Optional list of `{ source, target }` external input files, described below. |
| `sim_flags`, `sim_timeout` | Simulation options overriding the selected Design/Profile for this test. |

The test top-level process should call `log("ACT_TEST_PASS")` after its checks
pass. `import` PRS tests can import `aak_dut.act` to load the selected
synthesized DUT. AAK creates a fresh wrapper for `ptype` binding and exposes the
test under `bench` for native simulator command scripts.

### Options

These fields are accepted in `defaults`, `[designs.NAME]` and `[profiles.NAME]`.
Tests accept only `sim_flags` and `sim_timeout`.

| Field | Value / default |
| --- | --- |
| `synth_mode` | `ring` (default) or `decomp`. Decomposition runs before ring synthesis. |
| `channel` | Synthesis channel name. Default `bd`. |
| `synth_flags` | Array of synthesizer arguments. Default `["-E", "abc"]`. |
| `decomp_flags` | Array of decomposition arguments. Default `["-O"]`. |
| `act_flags` | Array of arguments passed to ACT tools. Default empty. |
| `dflow_flags` | Array of `dflowmap` arguments. Default empty. |
| `netlist_flags` | Array of `prs2net` arguments. Default empty. |
| `sim_flags` | Array of `actsim` arguments. Default empty. |
| `sim_timeout` | Per-simulator GNU timeout duration. Default `30s`; `0` disables this timer. |
| `netlist_tech` | ACT technology name or absolute path to a technology configuration directory. Required for `netlist`. |
| `act_configs` | Array of ACT configuration files, in include order. Default empty. |
| `config_deps` | Array of additional build inputs for Make dependency tracking. Default empty. |
| `prs_refine` | Non-negative integer refinement. Derived by default after overrides: `1` for ring, `2` for decomp, `0` for a native `prs` flow. |
| `prs_top` | Synthesized PRS top process. Derived by default from `top`, `synth_mode` and `decomp_top`. |
| `decomp_top` | Top process after decomposition. Derived as `decomp_<top>` when possible. |

Tool arguments are TOML string arrays with one argv element per string. AAK
handles Make expansion and shell quoting; do not add shell quoting around an
argument. Do not put `-cnf` in tool flags or `ACT_STD_CMDLINE`; use
`act_configs` instead.

Overrides are applied in this order: built-in defaults, `defaults`, the Design,
the selected Profile, then the Test's simulation fields. Scalars are replaced;
arrays are replaced as a whole, and `[]` explicitly clears an inherited array.
An omitted value inherits. Generated top names and `prs_refine` are derived
after the override. If a qualified `top` cannot be derived by the default naming
convention, set `decomp_top` or `prs_top` explicitly.

Relative paths in configuration resolve from the project root. Absolute paths
are allowed for explicit external dependencies. Paths passed through Make and
ACT must still contain only the ordinary ASCII filename characters listed
above.

### Multiple Designs and Profiles

A multi-Design project should make test ownership explicit. For example:

~~~toml
schema_version = 1
default_design = "main"

[defaults]
sim_timeout = "30s"

[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
profiles = ["default", "decomp"]
default_profile = "default"
sim_test = "main/chp"
prs_test = "main/prs"

[designs.alt]
source = "src/alt.act"
top = "alt"
flow = "chp"
profiles = ["default", "split"]
default_profile = "default"

[profiles.decomp]
synth_mode = "decomp"

[profiles.split]
synth_mode = "decomp"

[tests."main/chp"]
design = "main"
source = "tests/main_test.act"

[tests."main/prs"]
design = "main"
profile = "decomp"
source = "tests/main_prs_test.act"
dut = "ptype"

[tests."alt/chp"]
design = "alt"
source = "tests/alt_chp_test.act"
~~~

Use the global options before the command to select a combination:

~~~sh
aak list designs
aak --design main list profiles
aak --design main --profile decomp synth
aak --design alt --profile split test alt/chp
aak --design main test
aak test main/prs
aak test --all
~~~

Without `--design`, `default_design` is used, or the sole Design is selected.
Without `--profile`, a Design's `default_profile` is used, or its sole enabled
Profile. Unknown or disabled selections are errors.

### Test discovery

With exactly one Design and no `[[discovery]]` rules, AAK discovers
`tests/*_test.act` non-recursively. Discovery IDs are project-relative paths
with the leading `tests/` and final `.act` removed. The filename stem is the
test top. A filename ending in `_prs_test.act` selects PRS; other matches select
CHP. Files are skipped if a registration already covers the same Design and
source.

In a multi-Design project, discovery roots and ownership must be explicit.
`[[discovery]]` rules replace the implicit single-Design default:

~~~toml
[[discovery]]
root = "tests/main"
design = "main"
recursive = true

[[discovery]]
root = "tests/alt"
design = "alt"
~~~

`root` must be inside the project. `design` is required when there is more than
one Design. `recursive` defaults to false. Discovery does not follow symbolic
links. Explicit `[tests."ID"]` registration takes precedence over a discovered
item with the same Design and source; other duplicate IDs or duplicate discovery
paths are errors.

## Commands

All options go before the command. The common options are:

| Option | Meaning |
| --- | --- |
| `--project-dir DIR` | Project root. Default is the current directory. |
| `--design NAME`, `--profile NAME` | Select a Design/Profile for the command. Empty names are rejected. |
| `--timeout DURATION` | Lock wait and operation deadline, using Go duration syntax such as `45s` or `5m30s`. Defaults to no deadline except `sim`, `sim-prs` and `test`, which default to `15m`. `0` disables it. |
| `--sim-log-limit BYTES` | Positive per-simulation log cap. Default `67108864` (64 MiB). |
| `--json` | Versioned JSON output: inventory for `list`, final execution result for `sim`, `sim-prs` and `test`. |

| Command | Action |
| --- | --- |
| `aak init` | Create the minimal example project in the project directory. |
| `aak doctor` | Check `ACT_HOME` and the tools required by the selected Design's flow and `netlist_tech`. |
| `aak check` | Parse and elaborate the selected Design. |
| `aak dflow` | Map an ACT Dataflow Design (`flow = "dataflow"`) to CHP. |
| `aak synth` | Synthesize the selected Design and print its main product path. |
| `aak netlist` | Generate a SPICE netlist using `netlist_tech` and print its path. |
| `aak sim` | Run the selected Design's CHP test. |
| `aak sim-prs` | Run the selected Design's PRS test. |
| `aak test [ID\|--all]` | Run one test, the selected Design's tests, or every project test. |
| `aak clean` | Remove TOML build products, optionally restricted by `--design` and `--profile`. |
| `aak list designs\|profiles\|tests` | Show project objects without running Make. |
| `aak help`, `aak --help` | Show commands and options. |
| `aak version`, `aak --version` | Show the CLI version and Make backend SHA-256. |

The TOML command exit status is `0` on success, `2` for argument, configuration
or selection errors, and `1` when the selected operation fails. Diagnostics are
written to standard error.

### Test selection

- `test ID` uses the test's Design; `--design` must agree if present. A fixed
  Profile on the test takes precedence and conflicts with a different explicit
  `--profile` are errors.
- `test` runs the selected Design's tests. Without `--profile`, unbound tests
  use the Design's default Profile and fixed-profile tests use their own Profile.
  With an explicit `--profile`, tests fixed to another Profile are excluded.
- `test --all` takes no test ID, `--design` or `--profile`. It runs each project
  test once; fixed bindings take precedence, and unbound tests use the Design's
  default or sole enabled Profile.
- `sim` uses the Design's `sim_test` for CHP, and `sim-prs` uses `prs_test` for
  PRS. Without a configured default, exactly one eligible test of that model is
  required.
- The complete selection is resolved before any work starts. Empty or ambiguous
  selections fail. Sets are sorted by Design, effective Profile and full test
  ID. Execution is serial and stops at the first failure. As soon as a test
  successfully publishes its terminal result, AAK prints
  `<ID>: PASS (log: PATH)` with its actual `sim.log` path. Later tests may
  still fail and make the whole command fail.

### Simulations, logs and limits

Each test runs in a new directory under the combination's build tree. AAK
saves the simulator output it captures from stdout and stderr in `sim.log`,
within the configured size and output drain limits. On failure AAK reports the
failed, cancelled or incomplete test, Design, Profile, observed error, and the
actual `sim.log` path when one exists. The diagnostic includes up to the last
4096 captured bytes once per log. Raw GNU Make and toolchain diagnostics remain
visible separately. Capture may be partial, the log may later be removed, and
the tail may omit the cause. The log limit applies to captured `sim.log` files.
Files written directly by tools and accumulated runs have their own disk
footprint. Use the execution result to determine the outcome.

An explicit `.sim` command file is read and staged during the input phase.
An unreadable or disappearing command source is therefore an input failure,
before simulation starts; the simulator never reads the original file later.

`--sim-log-limit BYTES` caps each `sim.log`. Writing past the cap fails the
test, even if the log already contains `ACT_TEST_PASS`. `sim_timeout` covers
each simulator invocation and uses GNU `timeout` duration syntax; it defaults to
`30s`, and `0` disables the per-simulator timer. `--timeout` is separate: it
covers project and configuration loading, lock waits, Make work and all tests of
the command, and defaults to `15m` for `sim`, `sim-prs` and `test`. Passing
`--timeout 0` disables the overall deadline. Configuration loading and test
discovery use synchronous filesystem calls. A cancellation or an already
expired deadline cannot interrupt a synchronous filesystem call that is still
in progress: that call must return before AAK can observe the cancellation or
deadline and fail. AAK checks the shared deadline after selection before
acquiring locks or starting Make.

GNU `timeout` still enforces `sim_timeout` with its existing TERM, kill-after,
KILL and process-group behaviour. AAK does not treat a process exit status
alone as proof that the original simulation limit expired: a command can
voluntarily return the same status, and GNU `timeout` also handles other
termination signals through the same cleanup path. The current backend
therefore reports such simulation terminations as `simulation-failed` unless
the simulation helper has evidence of a more specific outcome, such as a log
limit violation or cancellation it observed locally. The diagnostic may mention
the configured timer and uncertainty about expiry. The simulation limit and
the overall command deadline remain separate mechanisms.

The CLI supervises each Make invocation as a Linux process group. Cancellation
or a command deadline sends TERM, allows a bounded shutdown, then sends KILL and
reaps remaining group members. A simulator timeout or log overflow stops the
simulator through the timer and remaining group members are collected when Make
exits. Output draining is bounded; an open pipe or a slow output receiver can
cause a drain timeout. A process that deliberately leaves the process group
(for example with `setsid`) may survive.

Each supervisor can distinguish exits it observes before its own intervention
from statuses collected during cleanup. Diagnostics report observed tool
errors and supervision events. Concurrent secondary errors and their exact
ordering across processes may be unavailable.

### ACT configuration

List project `.conf` files in `act_configs` in include order. AAK passes one ACT
configuration entry: the project includes first, followed by stage-specific
settings. Synthesis selects its local cache directory, and simulation selects
its default model and appends the PRS test harness to the CHP type table. Keep
`-cnf` out of `act_flags`, `sim_flags` and `ACT_STD_CMDLINE`.

Use absolute paths for `include` directives inside configuration files. ACT
resolves a relative include using its own search path, which can include the
working directory; AAK runs some tools from stage directories. List nested
include files and other external build inputs in `config_deps` so editing them
invalidates dependent artifacts. AAK adds `config_deps` as Make prerequisites;
ACT still loads the files through the project's includes. A common pattern is:

~~~toml
[designs.main]
act_configs = ["conf/project.conf"]
config_deps = ["conf/leaf.conf"]
~~~

The build fingerprint includes effective build settings, the ACT configuration
paths and order, the embedded rules, tool executable metadata, the Make values
of `ACT_HOME`, `CAD_HOME` and `ACT_TECH`, the Make origins of `CAD_HOME` and
`ACT_TECH`, the ordered `ACT_PATH` search
path, and metadata for files under `ACT_HOME/conf`, `ACT_HOME/lib`,
`ACT_HOME/act` and `ACT_HOME/actflow_git_rev` when present. Test registration,
generated vectors, simulation-only options and the raw TOML text are not part
of the synthesis fingerprint. Source files and imports reported by `adepend`
are tracked by Make using modification times; `config_deps` covers files Make
cannot discover on its own. Keep these settings and external libraries fixed
for reproducible builds.

If a file earlier in an unchanged search path can shadow a tracked import, AAK
does not scan search directories for new candidates. Clean the affected
products after such a change, or add a stamp file to `config_deps`, touch the
stamp whenever resolution can change, and clean after restoring inputs with
preserved timestamps. For a `netlist_tech` specified as an absolute directory,
each `netlist` invocation reruns `prs2net` because `adepend` does not see its
`-T` selection; upstream products still use normal incremental rules. AAK
neither snapshots external technology directories nor assigns a new output
path for edits at the same location.

## External test vectors

Register input files on a test with `inputs`. Each `source` is a file relative
to the project root (or an absolute path). Each `target` is a literal relative
path in the test's run directory; it may contain spaces and subdirectories.
AAK copies the declared regular files byte-for-byte into each new run directory
before starting the simulator. A missing or changed input is read again on the
next run, and input changes do not force synthesis to rerun. Targets cannot
escape the run directory, collide with one another, or overwrite generated
files such as `sim.conf`, `aak_dut.act`, `top.act`, `commands` and `sim.log`.

~~~toml
[tests."alt/vectors"]
design = "alt"
source = "tests/alt_vectors_prs_test.act"
sim = "tests/alt_vectors.sim"
inputs = [
    { source = "generated/vector 0.txt", target = "_infile_.0" },
    { source = "generated/expected.txt", target = "by value/expected output.txt" },
]
~~~

The ACT simulation code opens the staged files. For example, a configuration
can name them for the `sim::file` interface:

~~~text
begin sim
begin file
string_table name_table "_infile_.0" "by value/expected output.txt"
end
end
~~~

The test source then uses `sim::file::openr(0)` and `sim::file::openr(1)` to
read the two files. Generate or update the source files before invoking AAK;
registration and `aak list` do not require the vector files to exist yet. See
[tests/init-act-regression.sh](https://github.com/Absense4C53/aak/blob/main/tests/init-act-regression.sh) for a complete
working example that adds a Design, Profile and external-vector test to a
generated project.

### Machine-readable execution results

`aak --json sim`, `aak --json sim-prs` and `aak --json test` print one
versioned execution object. `list --json` remains the separate inventory
described below. Human progress and diagnostics, including the live `PASS`
lines, go to stderr in JSON mode. Build and simulator output also remains on
stderr or in the existing logs, never on machine stdout. A typical failed
command is:

~~~json
{
  "version": 1,
  "kind": "execution",
  "command": "test",
  "status": "failed",
  "tests": [
    {
      "id": "suite/second",
      "design": "logic",
      "profile": "default",
      "status": "failed",
      "error": {"code": "simulation-failed", "message": "exit status 7"},
      "run_dir": "/project/build/.../run.x",
      "log_path": "/project/build/.../run.x/sim.log"
    },
    {"id": "suite/later", "design": "logic", "profile": "default", "status": "not_run"}
  ]
}
~~~

The top-level fields are:

| Field | Presence and meaning |
| --- | --- |
| `version` | Required integer, initially `1`. |
| `kind` | Required string, `"execution"`. |
| `command` | Required string: `"sim"`, `"sim-prs"` or `"test"`. |
| `status` | Required. `succeeded` means the whole operation completed successfully. `failed` means it failed or success could not be confirmed. `invalid` means the request was invalid. |
| `error` | Optional command error with required string fields `code` and `message`. Required for `invalid` and absent for `succeeded`. A confirmed command cancellation or deadline is reported even alongside failed tests. An ordinary backend failure may be represented by the failed test alone. A control failure after passing tests has its own command error. |
| `tests` | Required array. All selected tests appear once in execution order for a valid execution, including `not_run` and `incomplete`. Configuration or selection failures found before a selection exists use an empty array. |

Each test has required string fields `id`, `design`, `profile` and `status`.
Its `error` object uses the same `code` and `message` fields and is present
for `failed`, `cancelled` and `incomplete`, absent for `passed` and `not_run`.
Optional string fields `run_dir` and `log_path` appear only when that actual
path was observed; they may be absent, and their containing directory layout
is not part of the interface.

Test status and error code are separate. Status describes the disposition;
new failure reasons can use new codes without adding statuses:

| Test status | Meaning |
| --- | --- |
| `passed` | A trustworthy successful test outcome was recorded. The command can still fail during later tests or cleanup. |
| `failed` | A trustworthy terminal failure was recorded. Its full cause and any connection to cancellation may be unknown. Known v1 codes include `input-failed`, `simulation-failed`, `simulation-timeout` and `log-limit-exceeded`. `simulation-timeout` is reserved for a backend that can establish timer expiry. The current GNU timeout backend uses `simulation-failed` for ambiguous exits. |
| `cancelled` | The test's execution evidence supports cancellation. Its code is `cancelled`. |
| `not_run` | AAK obtained no evidence that the test started. The test has no error object. |
| `incomplete` | There is execution evidence without a complete, trustworthy terminal result. Known v1 codes are `missing-result` and `invalid-result`. |

Command error codes in v1 include `deadline-exceeded`, `cancelled`,
`control-failed`, `project-unavailable`, `invalid-configuration` and
`invalid-selection`. A command error describes the problem observed by the
top-level AAK process. Test results describe the evidence recorded for each
attempt. For example, a top-level user cancellation and a test's
`simulation-failed` signal exit can both describe the same run. A cancelled
command can also contain `incomplete` tests. A later command error leaves
trustworthy test results intact.

`status` and `error.code` are the machine-readable fields. `error.message`
is informative, may change wording, and must not be parsed to classify a
result. Codes are extensible: a v1 consumer must not reject the document
merely because a code is unknown; it should retain the known status and
treat the reason as unrecognized rather than as success. Unknown object
fields must be ignored. A consumer must reject an unsupported `version` and
must not treat an unknown status as success. A truncated document is not a
result.

On a normal controlled return, `0` means the requested operation completed
successfully and met its required success conditions. `1` means the operation
failed or success could not be confirmed. `2` means invalid arguments,
configuration or selection. External forced termination can bypass these
returns. Failure to write the complete JSON also returns `1`. Except for that
output failure, a syntactically valid `--json` execution invocation produces a
result for configuration or selection errors, including an explicitly empty
`--design` or `--profile` value (`invalid-selection`). Errors in CLI flag
syntax or invocation shape still use ordinary usage diagnostics. stdout is intended
to contain only the final object when it can be written; ordinary pipes do
not provide an atomic-write guarantee, so consumers must first verify that
they received a complete, parseable object. stderr is human-only and is not
a stable machine interface. Logs, tails and raw tool output are never
embedded in the JSON object.

A closed stdout pipe is a result-write failure: the command exits `1` without
being terminated by SIGPIPE. If stderr is closed while AAK is forwarding live
progress or raw output, that forwarding failure is handled by the normal
supervision path: its processes are terminated and reaped. If stdout remains
writable, the final result reports the command failure and the process exits
`1`. If no stderr output was required, a successful command is unaffected.

## Project objects and build products

List objects without an ACT installation, Make or any build products:

~~~sh
aak list designs
aak --design main list profiles
aak list tests
aak --json list tests
~~~

Text output is tab-separated. Designs show name and flow; profiles show name;
tests show ID, Design, model and fixed Profile (`-` when unbound). `--json`
prints an object with `"version": 1` and one array:

| Array | Item fields |
| --- | --- |
| `designs` | `name`, `flow` |
| `profiles` | `name`, `designs` (sorted enabling Designs within the filter) |
| `tests` | `id`, `design`, `model`, optional `fixed_profile` |

Lists are sorted by name or full test ID. `--design` before `list` filters the
inventory. `list` does not accept `--profile`.

Builds and tests use the project-local tree:

~~~text
build/aak-toml/<design>/<profile>/<fingerprint>/
~~~

Inside a fingerprint directory you can find products such as `source.d`,
`checked.act`, `project.conf`, `prs-flat.act`, `design.sp`, and stage
directories `dflow/`, `decomp/` and `ring/` with `current` symbolic links to
immutable run directories. Test run directories are under
`tests/<test-id>/run.*/`, with `sim.log` inside each run that reached the
simulator. `aak synth` prints the main synthesized product path and `aak netlist`
prints the netlist path. Successful tests print `<ID>: PASS (log: PATH)`; a
failed attempt with a log prints its path once before the bounded output tail.

A build acquires a shared project lock and an exclusive lock for the selected
Design/Profile combination. Tests within one combination reuse upstream
products. Locks live in `.aak-locks/` under the project root, outside the
cleanable tree, and survive `clean`. `--timeout` covers lock waiting as well as
execution; cancellation while waiting leaves products untouched.

## Cleaning products

~~~sh
aak clean
aak --design main clean
aak --design main --profile decomp clean
~~~

With no selection, `clean` removes the project's entire `build/aak-toml` tree.
`--design D clean` removes all Profiles' products for Design D.
`--design D --profile P clean` removes one combination. `--profile` requires an
explicit `--design`. Scope names are checked for syntax and need not still be
declared in `aak.toml`, so products of removed Designs and Profiles can be
cleaned. A missing subtree is a successful no-op.

Cleanup takes the exclusive project lock. AAK refuses to use symlinks or
non-directory components for its build and lock paths and removes only the
selected AAK subtree without following links inside it. Legacy `build/aak`
products, unrelated files under `build/`, source files, other projects and lock
files are left alone. Cancellation during removal can leave part of a tree for
a subsequent `clean`.

## Migrating from `aak.config.mk`

The legacy `aak.config.mk` project entry has been removed. AAK now uses only
`aak.toml`. If a project still contains `aak.config.mk`, AAK reports that it is
no longer supported and points to this section; it does not rename, rewrite or
delete the file or any project artifact. When both `aak.toml` and
`aak.config.mk` exist, AAK reports the conflict instead of choosing one. GNU
Make remains the internal backend, but directly invoking `make -f Makefile.aak`
against project variables is no longer a supported interface.

Migrate manually:

1. Back up the old file and remove it from the active project root. For example,
   move it outside the project, or rename it to `aak.config.mk.bak` (only the
   exact filename `aak.config.mk` triggers the rejection).
2. Create `aak.toml` with `schema_version = 1`, then translate the old settings
   using the table below. A single-Design project can omit `[designs.*]` and
   rely on the defaults described above; a project with several Designs or
   Profiles should declare its Designs, Profiles and tests explicitly.
3. Translate dynamic Make constructs (`$(if ...)`, conditionals, computed
   variables, `?=`, `+=`, command-line overrides) by hand into Designs,
   Profiles and tests. TOML has no Make expression language.
4. Run `aak list designs`, `aak list tests`, `aak doctor`, `aak check`,
   `aak synth`, synthesis for each Profile (for example
   `aak --design NAME --profile NAME synth`), `aak sim`, `aak sim-prs` and
   `aak test --all`, and compare results with the old workflow.
5. Keep the old file until the comparison passes. TOML builds write to
   `build/aak-toml/`; the old `build/aak/` products are not reused and
   `aak clean` does not remove them. Delete old caches separately after you no
   longer need them.

| Old `aak.config.mk` value | `aak.toml` replacement |
| --- | --- |
| `SOURCE` | `designs.<name>.source` |
| `TOP` | `designs.<name>.top` |
| `FLOW` | `designs.<name>.flow` |
| `SYNTH_MODE` | `synth_mode` in a Profile, Design or `defaults` |
| `CHANNEL` | `channel` |
| `SYNTH_FLAGS`, `DECOMP_FLAGS`, `DFLOW_FLAGS`, `ACT_FLAGS`, `NETLIST_FLAGS` | `synth_flags`, `decomp_flags`, `dflow_flags`, `act_flags`, `netlist_flags` as string arrays |
| `SIM_FLAGS`, `SIM_TIMEOUT` | `sim_flags`, `sim_timeout` |
| `DECOMP_TOP`, `PRS_TOP`, `PRS_REFINE` | `decomp_top`, `prs_top`, `prs_refine` |
| `ACT_CONFIGS` | `act_configs`, preserving include order |
| `CONFIG_DEPS` | `config_deps` |
| `NETLIST_TECH` | `netlist_tech` (technology name or absolute directory) |
| `SIM_TEST`, `PRS_TEST` | `designs.<name>.sim_test`, `designs.<name>.prs_test` |
| `PRS_TEMPLATE_TESTS` | Register each listed test under `[tests."ID"]` with `dut = "ptype"` |
| `tests/*_test.act` and `tests/*_prs_test.act` discovery | Single-Design default discovery still matches this layout; multi-Design projects need explicit `[[discovery]]` rules or `[tests."ID"]` registrations |
| Automatically loading `tests/<test-name>.sim` | Not automatic in TOML mode; set `sim = "tests/<test-name>.sim"` on that test |

`PRS_TEMPLATE_TESTS` is the important non-obvious mapping: in TOML mode a PRS
test defaults to `dut = "import"`. The generated example's PRS test uses a
`template<ptype(...) DUT>` process and therefore explicitly sets
`dut = "ptype"`.

The legacy Make target loaded `tests/<test-name>.sim` automatically when that
file existed beside `tests/<test-name>.act`. TOML mode does not search for a
same-named `.sim` file, for explicitly registered tests or for discovered
tests. To retain native simulator commands, set `sim` on the test registration:

~~~toml
[tests."main/prs"]
design = "main"
source = "tests/main_prs_test.act"
dut = "ptype"
sim = "tests/main_prs_test.sim"
~~~

The `sim` path is resolved from the project root; an absolute path is allowed.
Without `sim`, AAK generates its default simulator commands as before.

## Building from source

From the AAK checkout on Linux amd64, build with the local Go toolchain and
cgo disabled. This step requires Go and access to the module dependency, but
does not invoke Make or ACT.

~~~sh
CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -o /tmp/aak .
/tmp/aak --version
~~~

The v0.1.0 release toolchain is Fedora's Go 1.26.12 package. The Linux amd64
release candidate was built on Fedora Linux 44 under WSL2.
The [module](https://github.com/Absense4C53/aak/blob/main/go.mod) declares Go
1.18. The minimum Go version for building the CLI has not been established.

## Development verification

The [example/](https://github.com/Absense4C53/aak/tree/main/example/) directory contains a complete ACT project. From the
checkout root, run `aak --project-dir example list designs` to inspect it.
[resources.go](https://github.com/Absense4C53/aak/blob/main/resources.go) embeds the five project files, including
`example/.gitignore`. The `aak init` command writes them directly into the
new project root without the `example/` prefix. The separately embedded
`Makefile.aak` stays internal to AAK.

The full development verification suite (`bash tests/verify.sh`) passed on
Fedora Linux 44 under WSL2 with Fedora's Go 1.26.12 package. The Linux tests call
[`exec.Cmd.Environ`](https://pkg.go.dev/os/exec#Cmd.Environ), introduced in Go
1.19, so Go 1.18 cannot compile the full test suite. The minimum toolchain
for passing all checks has not been established.

From the AAK checkout on Linux or WSL, point `ACT_HOME` at an installed ACT
toolchain:

~~~sh
ACT_HOME=/opt/act GOTOOLCHAIN=local bash tests/verify.sh
~~~

The verification script uses the local Go toolchain with the race detector
(requiring cgo and a C compiler on the test host), `go vet`, GNU Make 4.3 or
newer, Bash, GNU coreutils, `cmp`, `flock` and the generic and sky130l ACT
configurations under `ACT_HOME/conf`. The actual ACT regressions need
`adepend`, `actflat`, `actsim`,
`synth2` with its ABC backend, `dflowmap` and `prs2net`.

The checks cover configuration loading and incremental builds, simulation
resource limits, PRS incremental rebuilds, toolchain environment and external
technology inputs, TOML locking and cleanup, TOML test execution with mock tools,
TOML test execution against real ACT, the generated-project workflow against
real ACT, ptype wrappers, Go race tests and `go vet`. Each shell regression has
its own time and file-size limits and reports its result; `verify.sh` exits
nonzero if any check fails.

## Acknowledgments

This project was developed with assistance from the ChatGPT and DeepSeek families.

## License

AAK is available under the MIT License. [MIT license text](LICENSE)

The ACT toolchain and its libraries are subject to their respective upstream
licenses. See [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) for the Go runtime,
standard library and TOML parser notices.
