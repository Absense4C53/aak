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

  list designs|profiles|tests
                     List aak.toml objects without running Make
  init               Create an example project
  doctor             Check the ACT toolchain
  check              Parse and elaborate the design
  dflow              Map ACT Dataflow to CHP
  synth              Synthesize the design to PRS
  sim, sim-prs       Run the configured CHP or PRS test
  test [ID|--all]    Run a test, a design's tests or all TOML tests
  netlist            Generate a SPICE netlist for the configured technology
  clean              Remove build products (use --design or --design and --profile to narrow TOML scope)
  help, --help       Show this help
  version, --version Show the CLI version and Make backend SHA-256

  --project-dir DIR       Project directory (default current directory)
  --design NAME           Select an aak.toml design
  --profile NAME          Select an aak.toml profile
  --json                  Print a versioned JSON list
  --timeout DURATION      Lock wait and operation deadline (default 15m for sim and test, 0 otherwise)
  --sim-log-limit BYTES   Limit per simulation log (default 67108864)

Legacy projects use aak.config.mk. A project may only use one configuration file.
`

var (
	testName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	makePath = regexp.MustCompile(`^/[A-Za-z0-9_./+@~-]*$`)
)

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
	flags := flag.NewFlagSet("aak", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dir := flags.String("project-dir", ".", "project directory")
	design := flags.String("design", "", "design name")
	profile := flags.String("profile", "", "profile name")
	jsonList := flags.Bool("json", false, "JSON inventory")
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
	if emptySelection {
		fmt.Fprintln(stderr, "aak: --design and --profile require nonempty names")
		return 2
	}
	if *deadline < 0 || *logLimit <= 0 {
		fmt.Fprintln(stderr, "aak: --timeout must be nonnegative and --sim-log-limit must be positive")
		return 2
	}

	command, goal, dispatchErr := dispatch(flags.Args(), *showVersion)
	if dispatchErr != nil && !*showVersion && flags.Arg(0) == "test" {
		// The project mode determines which test argument grammar applies.
		command, goal = "test", "test"
	} else if dispatchErr != nil {
		fmt.Fprintf(stderr, "aak: %v (see aak --help)\n", dispatchErr)
		return 2
	}
	if *jsonList && command != "list" {
		fmt.Fprintln(stderr, "aak: --json requires list")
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
	if err == nil {
		tomlMode, modeErr := projectUsesTOML(project)
		if modeErr != nil {
			fmt.Fprintf(stderr, "aak: %v\n", modeErr)
			return 2
		}
		if command == "list" {
			if !tomlMode {
				fmt.Fprintln(stderr, "aak: list requires aak.toml")
				return 2
			}
			if *profile != "" {
				fmt.Fprintln(stderr, "aak: list does not accept --profile")
				return 2
			}
			return listObjects(project, goal, *design, *jsonList, stdout, stderr)
		}
		var build config.Configuration
		var tests []config.SelectedTest
		scope := buildScope{*design, *profile}
		if tomlMode {
			switch command {
			case "clean":
				err = scope.validate()
			case "sim", "sim-prs", "test":
				tests, err = selectTOMLTests(project, flags.Args(), *design, *profile)
			default:
				build, err = selectTOMLBuild(project, command, *design, *profile)
			}
			if err != nil {
				fmt.Fprintf(stderr, "aak: %v\n", err)
				return 2
			}
		} else if selectionSet {
			fmt.Fprintln(stderr, "aak: --design and --profile require aak.toml")
			return 2
		}
		if dispatchErr != nil && !tomlMode {
			fmt.Fprintf(stderr, "aak: %v (see aak --help)\n", dispatchErr)
			return 2
		}
		if command == "init" {
			err = initProject(project)
			if err == nil {
				fmt.Fprintf(stdout, "Initialized AAK project in %s\n", project)
				return 0
			}
		} else {
			// Configuration and discovery run synchronously. Check the shared
			// deadline before acquiring any locks or starting Make.
			if err := ctx.Err(); err != nil {
				fmt.Fprintf(stderr, "aak: %s failed: %v\n", goal, err)
				return 1
			}
			if tomlMode {
				switch command {
				case "clean":
					err = cleanTOML(ctx, project, scope, stdout, stderr)
				case "sim", "sim-prs", "test":
					_, err = runTOMLTests(ctx, project, tests, *logLimit, stdin, stdout, stderr)
				default:
					err = runTOMLMake(ctx, project, goal, build, stdin, stdout, stderr)
				}
				if err != nil {
					fmt.Fprintf(stderr, "aak: %s failed: %v\n", goal, err)
					return 1
				}
				return 0
			}
			err = runMake(ctx, project, goal, *logLimit, stdin, stdout, stderr)
			if err == nil {
				return 0
			}
		}
	}
	if dispatchErr != nil {
		fmt.Fprintf(stderr, "aak: %v (see aak --help)\n", dispatchErr)
		return 2
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() > 0 {
		return exitErr.ExitCode()
	}
	fmt.Fprintf(stderr, "aak: %v\n", err)
	return 1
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
	case "doctor", "check", "dflow", "synth", "sim", "sim-prs", "test", "netlist", "clean":
		goal = command
	default:
		return "", "", fmt.Errorf("unknown command %q", command)
	}
	if command == "test" && len(args) == 2 && testName.MatchString(args[1]) {
		return command, "test-" + args[1], nil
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

func runMake(ctx context.Context, project, goal string, logLimit int64, stdin *os.File, stdout, stderr io.Writer) error {
	config := filepath.Join(project, "aak.config.mk")
	info, err := os.Stat(config)
	if err != nil {
		return fmt.Errorf("read project configuration: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("project configuration %q must be a regular file", config)
	}
	backend, err := releaseBackend()
	if err != nil {
		return fmt.Errorf("release Make backend: %w", err)
	}

	return runBackend(ctx, project, stdin, stdout, stderr, nil, "-f", backend,
		fmt.Sprintf("aak_runner=/proc/%d/exe", os.Getpid()),
		fmt.Sprintf("aak_log_limit=%d", logLimit), "--", goal)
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
