package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Absense4C53/aak/internal/config"
)

const version = "0.1.0-dev"

const usage = `Usage: aak [options] <command>

  init               Create an example aak.toml project
  doctor             Check the ACT toolchain for the selected design
  check              Parse and elaborate the design
  dflow              Map ACT Dataflow to CHP
  synth              Synthesize the design to PRS
  sim, sim-prs       Run the configured CHP or PRS test
  test [ID|--all]    Run a test, a design's tests or all TOML tests
  netlist            Generate a SPICE netlist for the configured technology
  clean              Remove TOML build products (narrow with --design and --profile)
  list designs|profiles|tests
                     List aak.toml objects without running Make
  help, --help       Show this help
  version, --version Show the CLI version and Make backend SHA-256

  --project-dir DIR       Project directory (default current directory)
  --design NAME           Select an aak.toml design
  --profile NAME          Select an aak.toml profile
  --json                  Print versioned JSON for list or an execution command
  --timeout DURATION      Lock wait and operation deadline (default 15m for sim and test, 0 otherwise)
  --sim-log-limit BYTES   Limit per simulation log (default 67108864)

Projects are configured by aak.toml. aak.config.mk is no longer supported;
see the README for manual migration from aak.config.mk.
`

var makePath = regexp.MustCompile(`^/[A-Za-z0-9_./+@~-]*$`)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "__sim":
			os.Exit(runSimulation(os.Args[2:], ""))
		case "__stage-test":
			os.Exit(stageTest(os.Args[2:]))
		case "__test-sim":
			os.Exit(runTestSimulation(os.Args[2:]))
		}
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	// Writes to a closed stdout/stderr pipe must return EPIPE so supervision
	// and result-output errors follow their normal paths. Notify (rather than
	// Ignore) keeps children's default SIGPIPE behaviour across exec.
	pipeSignals := make(chan os.Signal, 1)
	signal.Notify(pipeSignals, syscall.SIGPIPE)
	defer signal.Stop(pipeSignals)

	flags := flag.NewFlagSet("aak", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dir := flags.String("project-dir", ".", "project directory")
	design := flags.String("design", "", "design name")
	profile := flags.String("profile", "", "profile name")
	jsonOutput := flags.Bool("json", false, "JSON output")
	showVersion := flags.Bool("version", false, "show version")
	deadline := flags.Duration("timeout", 0, "operation deadline")
	logLimit := flags.Int64("sim-log-limit", 64<<20, "simulation log limit in bytes")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return 0
		}
		return 2
	}
	timeoutSet, selectionSet, emptySelection := false, false, false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "timeout":
			timeoutSet = true
		case "design", "profile":
			selectionSet = true
			emptySelection = emptySelection || f.Value.String() == ""
		}
	})
	if *deadline < 0 || *logLimit <= 0 {
		fmt.Fprintln(stderr, "aak: --timeout must be nonnegative and --sim-log-limit must be positive")
		return 2
	}

	command, goal, dispatchErr := dispatch(flags.Args(), *showVersion)
	if dispatchErr != nil {
		fmt.Fprintf(stderr, "aak: %v (see aak --help)\n", dispatchErr)
		return 2
	}
	executionCommand := command == "sim" || command == "sim-prs" || command == "test"
	jsonExecution := *jsonOutput && executionCommand
	if *jsonOutput && command != "list" && !executionCommand {
		fmt.Fprintln(stderr, "aak: --json requires list or an execution command")
		return 2
	}
	finishExecution := func(result *commandResult, exit int) int {
		renderExecutionDiagnostics(stderr, result)
		if jsonExecution {
			if err := writeExecutionJSON(stdout, command, result); err != nil {
				fmt.Fprintf(stderr, "aak: write execution result: %v\n", err)
				return 1
			}
		}
		return exit
	}
	if emptySelection {
		if executionCommand {
			return finishExecution(commandResultError(commandInvalid, codeInvalidSelection,
				"--design and --profile require nonempty names"), 2)
		}
		fmt.Fprintln(stderr, "aak: --design and --profile require nonempty names")
		return 2
	}
	switch command {
	case "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version":
		fmt.Fprintf(stdout, "aak %s (Make backend sha256:%s)\n", version, backendID)
		return 0
	}

	if command == "init" && selectionSet {
		fmt.Fprintln(stderr, "aak: init does not select a design or profile")
		return 2
	}
	ctx := context.Background()
	if command != "init" && command != "list" {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		if !timeoutSet && (command == "sim" || command == "sim-prs" || command == "test") {
			*deadline = 15 * time.Minute
		}
		if *deadline > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, *deadline)
			defer cancel()
		}
	}
	project, err := projectDir(*dir, command == "init")
	if err != nil {
		if executionCommand {
			return finishExecution(commandResultError(commandFailed, codeProjectUnavailable, err.Error()), 1)
		}
		fmt.Fprintf(stderr, "aak: %v\n", err)
		return 1
	}
	if command == "init" {
		if err := checkLegacyConfig(project); err != nil {
			fmt.Fprintf(stderr, "aak: %v\n", err)
			return 2
		}
		if err := initProject(project); err != nil {
			fmt.Fprintf(stderr, "aak: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Initialized AAK project in %s\n", project)
		return 0
	}
	if err := checkTOMLConfig(project); err != nil {
		if executionCommand {
			return finishExecution(commandResultError(commandInvalid, codeInvalidConfiguration, err.Error()), 2)
		}
		fmt.Fprintf(stderr, "aak: %v\n", err)
		return 2
	}
	if command == "list" {
		if *profile != "" {
			fmt.Fprintln(stderr, "aak: list does not accept --profile")
			return 2
		}
		return listObjects(project, goal, *design, *jsonOutput, stdout, stderr)
	}
	var build config.Configuration
	var tests []config.SelectedTest
	selectionCode := ""
	scope := buildScope{*design, *profile}
	switch command {
	case "clean":
		err = scope.validate()
	case "sim", "sim-prs", "test":
		tests, selectionCode, err = selectTOMLTests(project, flags.Args(), *design, *profile)
	default:
		build, err = selectTOMLBuild(project, command, *design, *profile)
	}
	if err != nil {
		if executionCommand {
			return finishExecution(commandResultError(commandInvalid, selectionCode, err.Error()), 2)
		}
		fmt.Fprintf(stderr, "aak: %v\n", err)
		return 2
	}
	// Configuration and discovery run synchronously. Check the shared
	// deadline before acquiring any locks or starting Make.
	if err := ctx.Err(); err != nil {
		if executionCommand {
			return finishExecution(finishCommandResult(initialTestResults(tests), err), 1)
		}
		fmt.Fprintf(stderr, "aak: %s failed: %v\n", goal, err)
		return 1
	}
	var execution *commandResult
	switch command {
	case "clean":
		err = cleanTOML(ctx, project, scope, stdout, stderr)
	case "sim", "sim-prs", "test":
		backendStdout := stdout
		if jsonExecution {
			// Keep machine stdout exclusive to the final document. Live PASS
			// and raw toolchain stdout remain visible on stderr.
			backendStdout = stderr
		}
		execution = runTOMLTests(ctx, project, tests, *logLimit, stdin, backendStdout, stderr)
	default:
		err = runTOMLMake(ctx, project, goal, build, stdin, stdout, stderr)
	}
	if execution != nil {
		exit := 0
		if execution.Status == commandInvalid {
			exit = 2
		} else if execution.Status != commandSucceeded {
			exit = 1
		}
		return finishExecution(execution, exit)
	}
	if err != nil {
		fmt.Fprintf(stderr, "aak: %s failed: %v\n", goal, err)
		return 1
	}
	return 0
}

func dispatch(args []string, showVersion bool) (command, goal string, err error) {
	if showVersion {
		if len(args) != 0 {
			return "", "", errors.New("--version takes no command")
		}
		return "version", "", nil
	}
	if len(args) == 0 {
		return "help", "", nil
	}
	command = args[0]
	switch command {
	case "list":
		if len(args) == 2 {
			switch args[1] {
			case "designs", "profiles", "tests":
				return command, args[1], nil
			}
		}
		return "", "", errors.New("list expects designs, profiles or tests")
	case "help", "version", "init":
		if len(args) != 1 {
			return "", "", fmt.Errorf("invalid arguments for %s", command)
		}
	case "doctor", "check", "dflow", "synth", "sim", "sim-prs", "test", "netlist", "clean":
		goal = command
	default:
		return "", "", fmt.Errorf("unknown command %q", command)
	}
	if command == "test" {
		if len(args) > 2 {
			return "", "", errors.New("invalid arguments for test")
		}
		return command, "test", nil
	}
	if len(args) != 1 {
		return "", "", fmt.Errorf("invalid arguments for %s", command)
	}
	return command, goal, nil
}

func projectDir(dir string, create bool) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if create && !makePath.MatchString(abs) {
		return "", fmt.Errorf("unsupported project path %q", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if create && os.IsNotExist(err) && filepath.Dir(abs) != abs {
		// Resolve and validate existing ancestors before creating any children.
		parent, parentErr := projectDir(filepath.Dir(abs), true)
		if parentErr != nil {
			return "", parentErr
		}
		path := filepath.Join(parent, filepath.Base(abs))
		if err := os.Mkdir(path, 0755); err != nil && !os.IsExist(err) {
			return "", err
		}
		resolved, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", fmt.Errorf("resolve project directory: %w", err)
	}
	if !makePath.MatchString(resolved) {
		return "", fmt.Errorf("unsupported project path %q", resolved)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project path %q is not a directory", resolved)
	}
	return resolved, nil
}

func runBackend(ctx context.Context, project string, stdin *os.File, stdout, stderr io.Writer, locks []*os.File, args ...string) error {
	cmd := exec.Command("make", args...)
	cmd.Dir = project
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// Use only the selected goal and makefile. Inherited Make settings can
	// otherwise inject options, rules, variable overrides, and jobserver state.
	cmd.Env = makeEnv(os.Environ())
	cmd.ExtraFiles = locks
	return supervise(ctx, cmd, stdout, stderr, true)
}

func makeEnv(env []string) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		switch strings.SplitN(entry, "=", 2)[0] {
		case "GNUMAKEFLAGS", "MAKEFLAGS", "MFLAGS", "MAKEFILES", "MAKEOVERRIDES", "MAKELEVEL", "PWD", "aak_runner", "aak_log_limit":
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}
