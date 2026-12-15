package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const version = "0.1.0-dev"

const usage = `Usage: aak [--project-dir DIR] <command>

  init               Create an example project
  doctor             Check the ACT toolchain
  check              Parse and elaborate the design
  dflow              Map ACT Dataflow to CHP
  synth              Synthesize the design to PRS
  sim, sim-prs       Run the configured CHP or PRS test
  test [NAME]        Run all discovered tests or tests/NAME.act
  netlist            Generate a SPICE netlist using NETLIST_TECH
  clean              Remove build/aak/
  help, --help       Show this help
  version, --version Show the CLI version and Make backend SHA-256

DIR defaults to the current directory. Build commands read aak.config.mk in DIR.
`

var (
	testName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	makePath = regexp.MustCompile(`^/[A-Za-z0-9_./+@~-]*$`)
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aak", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	dir := flags.String("project-dir", ".", "project directory")
	showVersion := flags.Bool("version", false, "show version")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return 0
		}
		return 2
	}

	command, goal, err := dispatch(flags.Args(), *showVersion)
	if err != nil {
		fmt.Fprintf(stderr, "aak: %v (see aak --help)\n", err)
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

	project, err := projectDir(*dir, command == "init")
	if err == nil {
		if command == "init" {
			err = initProject(project)
			if err == nil {
				fmt.Fprintf(stdout, "Initialized AAK project in %s\n", project)
				return 0
			}
		} else {
			err = runMake(project, goal, stdin, stdout, stderr)
			if err == nil {
				return 0
			}
		}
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

func runMake(project, goal string, stdin io.Reader, stdout, stderr io.Writer) error {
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

	cmd := exec.Command("make", "-f", backend, "--", goal)
	cmd.Dir = project
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	// Use only the selected goal and makefile. Inherited Make settings can
	// otherwise inject options, rules, variable overrides, and jobserver state.
	cmd.Env = makeEnv(os.Environ())
	return cmd.Run()
}

func makeEnv(env []string) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		switch strings.SplitN(entry, "=", 2)[0] {
		case "GNUMAKEFLAGS", "MAKEFLAGS", "MFLAGS", "MAKEFILES", "MAKEOVERRIDES", "MAKELEVEL", "PWD":
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}
