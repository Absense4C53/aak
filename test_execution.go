package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Absense4C53/aak/internal/config"
)

func selectTOMLTests(project string, args []string, design, profile string) ([]config.SelectedTest, string, error) {
	q := config.TestSelection{Design: design, Profile: profile}
	switch args[0] {
	case "sim":
		q.Model = "chp"
	case "sim-prs":
		q.Model = "prs"
	case "test":
		if len(args) > 2 || (len(args) == 2 && args[1] == "") {
			return nil, codeInvalidSelection, errors.New("test expects one ID or --all")
		}
		if len(args) == 2 {
			if args[1] == "--all" {
				q.All = true
			} else {
				q.ID = args[1]
			}
		}
	}
	p, err := config.Load(project)
	if err != nil {
		return nil, codeInvalidConfiguration, err
	}
	tests, err := p.SelectTests(q)
	if err != nil {
		return nil, codeInvalidSelection, err
	}
	if err := validateACTEnvironment(); err != nil {
		return nil, codeInvalidConfiguration, err
	}
	return tests, "", nil
}

func initialTestResults(tests []config.SelectedTest) []testResult {
	results := make([]testResult, len(tests))
	for i, test := range tests {
		results[i] = testResult{ID: test.ID, Design: test.Configuration.DesignName, Profile: test.Configuration.ProfileName, Status: testNotRun}
	}
	return results
}

func runTOMLTests(ctx context.Context, project string, tests []config.SelectedTest, logLimit int64, stdin *os.File, stdout, stderr io.Writer) *commandResult {
	results := initialTestResults(tests)
	err := runTestGroups(ctx, project, tests, results, logLimit, stdin, stdout, stderr)
	return finishCommandResult(results, err)
}

func runTestGroups(ctx context.Context, project string, tests []config.SelectedTest, results []testResult, logLimit int64, stdin *os.File, stdout, stderr io.Writer) error {
	root, err := openProjectRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	projectLock, err := lockProject(ctx, root, syscall.LOCK_SH)
	if err != nil {
		return err
	}
	defer projectLock.Close()

	for start := 0; start < len(tests); {
		first := results[start]
		end := start + 1
		for end < len(tests) && results[end].Design == first.Design && results[end].Profile == first.Profile {
			end++
		}
		scope := buildScope{first.Design, first.Profile}
		group := results[start:end]
		if err := runTestGroup(ctx, root, projectLock, scope, tests[start:end], group, logLimit, stdin, stdout, stderr); err != nil {
			return err
		}
		for _, result := range group {
			if result.Status != testPassed {
				return fmt.Errorf("test %s did not produce a successful result (%s)", result.ID, result.Status)
			}
		}
		start = end
	}
	return nil
}

func runTestGroup(ctx context.Context, root, projectLock *os.File, scope buildScope, tests []config.SelectedTest, results []testResult, logLimit int64, stdin *os.File, stdout, stderr io.Writer) error {
	comboLock, err := prepareBuildCombination(ctx, root, scope)
	if err != nil {
		return err
	}
	defer comboLock.Close()
	temp, err := newPlanDirectory()
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)

	buildDir := filepath.Join(root.Name(), filepath.Join(scope.components()...))
	var plan strings.Builder
	plan.WriteString(makePlan(tests[0].Configuration, buildDir, ""))
	fmt.Fprintf(&plan, "override aak_runner := /proc/%d/exe\noverride aak_log_limit := %d\n", os.Getpid(), logLimit)
	var goals, chp, prs []string
	for i, selected := range tests {
		if err := ctx.Err(); err != nil {
			return err
		}
		goal := fmt.Sprintf("aak-run-%d", i)
		goals = append(goals, goal)
		t := selected.Test
		if t.Model == "prs" {
			prs = append(prs, goal)
		} else {
			chp = append(chp, goal)
		}
		report := filepath.Join(temp, goal)
		spec, err := json.Marshal(testFiles{Source: t.Source, Sim: t.Sim, Inputs: t.Inputs})
		if err != nil {
			return err
		}
		if err := os.WriteFile(report+".inputs", spec, 0600); err != nil {
			return err
		}
		fmt.Fprintf(&plan, "override %s_id := %s\noverride %s_report := %s\n", goal, selected.ID, goal, report)
		fmt.Fprintf(&plan, "override %s_source := %s\noverride %s_top := %s\n", goal, t.Source, goal, t.Top)
		fmt.Fprintf(&plan, "override %s_sim := %s\noverride %s_dut := %s\n", goal, t.Sim, goal, t.DUT)
		fmt.Fprintf(&plan, "override %s_timeout := %s\noverride %s_flags := %s\n", goal, selected.Configuration.SimTimeout, goal, makeArgv(selected.Configuration.SimFlags))
	}
	fmt.Fprintf(&plan, "override aak_plan_chp := %s\noverride aak_plan_prs := %s\n", strings.Join(chp, " "), strings.Join(prs, " "))
	err = runBuildPlan(ctx, root.Name(), filepath.Join(temp, "plan.mk"), plan.String(),
		[]*os.File{projectLock, comboLock}, stdin, stdout, stderr, goals)
	for i, goal := range goals {
		r := &results[i]
		report := filepath.Join(temp, goal)
		observeErr := observeTestResult(report, r)
		readTestRunPaths(report, r)
		readTestLogTail(r)
		if observeErr != nil && err == nil {
			err = observeErr
		}
	}
	return err
}

type testFiles struct {
	Source, Sim string
	Inputs      []config.Input
}

// Make calls the CLI helper in the project root, with the combination lock
// still held and with any prerequisites already built.
func stageTest(args []string) int {
	if len(args) != 2 {
		simulationError(errors.New("invalid internal test staging arguments"))
		return 1
	}
	report := args[0]
	if err := recordPhaseStart(report, phaseInput); err != nil {
		simulationError(fmt.Errorf("record test input start: %w", err))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir, err := prepareTestRun(ctx, report, args[1])
	if err != nil {
		outcome := phaseOutcome{Status: testFailed, Error: &resultError{Code: codeInputFailed, Message: err.Error()}}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome.Status, outcome.Error.Code = testCancelled, codeCancelled
		}
		if writeErr := recordPhaseResult(report, phaseInput, outcome); writeErr != nil {
			simulationError(writeErr)
			simulationError(err)
			return 1
		}
		return 1
	}
	if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
		simulationError(fmt.Errorf("record test input result: %w", err))
		return 1
	}
	fmt.Println(dir)
	return 0
}

func runTestSimulation(args []string) int {
	if len(args) == 0 {
		simulationError(errors.New("missing internal simulation report path"))
		return 1
	}
	return runSimulation(args[1:], args[0])
}

func prepareTestRun(ctx context.Context, report, parent string) (string, error) {
	data, err := os.ReadFile(report + ".inputs")
	if err != nil {
		return "", err
	}
	var spec testFiles
	if err := json.Unmarshal(data, &spec); err != nil {
		return "", err
	}
	if err := checkTestFile(spec.Source); err != nil {
		return "", fmt.Errorf("test source: %w", err)
	}
	if spec.Sim != "" {
		if err := checkTestFile(spec.Sim); err != nil {
			return "", fmt.Errorf("simulation commands: %w", err)
		}
	}
	project, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := openProjectRoot(project)
	if err != nil {
		return "", err
	}
	defer root.Close()
	rel, err := filepath.Rel(project, parent)
	if err != nil || !strings.HasPrefix(rel, "build/"+tomlBuildDir+"/") {
		return "", fmt.Errorf("invalid test run parent %q", parent)
	}
	dir, err := openBuildDirectory(root, strings.Split(rel, "/"), true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	run, err := os.MkdirTemp(fmt.Sprintf("/proc/self/fd/%d", dir.Fd()), "run.")
	if err != nil {
		return "", fmt.Errorf("create test run directory: %w", err)
	}
	path := filepath.Join(dir.Name(), filepath.Base(run))
	if err := os.WriteFile(report+".run", []byte(path), 0600); err != nil {
		return "", err
	}
	for _, input := range spec.Inputs {
		if err := copyTestInput(ctx, run, input); err != nil {
			return "", fmt.Errorf("stage input %q -> %q: %w", input.Source, input.Target, err)
		}
	}
	if err := stageSimulationCommands(ctx, run, spec.Sim); err != nil {
		return "", fmt.Errorf("simulation commands: %w", err)
	}
	return path, ctx.Err()
}

func checkTestFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q must be a regular file", path)
	}
	return nil
}

func copyTestInput(ctx context.Context, run string, input config.Input) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkTestFile(input.Source); err != nil {
		return err
	}
	// Recheck the opened file. A source replaced by a FIFO between stat and
	// open must neither block staging nor be accepted as a regular input.
	src, err := os.OpenFile(input.Source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source must be a regular file")
	}
	target := filepath.Join(run, input.Target)
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, &contextFileReader{ctx: ctx, file: src})
	closeErr := dst.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(target)
	}
	return err
}

// An explicit .sim file is per-test input. Read and materialize it during the
// input phase so an unreadable or disappearing source is an input failure,
// not an unexplained gap between input completion and simulation start.
func stageSimulationCommands(ctx context.Context, run, source string) error {
	if source == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source must be a regular file")
	}
	target := filepath.Join(run, "commands")
	dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, &contextFileReader{ctx: ctx, file: src})
	if err == nil {
		_, err = io.WriteString(dst, "\nquit\n")
	}
	closeErr := dst.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(target)
	}
	return err
}
