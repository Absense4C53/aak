package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newJSONTestProject(t *testing.T, root, name, timeout string) string {
	t.Helper()
	project := filepath.Join(root, name)
	if err := os.Mkdir(project, 0755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"src", "tests", "generated"} {
		if err := os.Mkdir(filepath.Join(project, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(project, "src/main.act"), "", 0644)
	writeTestFile(t, filepath.Join(project, "aak.toml"), `schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
sim_test = "first"
[tests.first]
design = "main"
source = "tests/first.act"
top = "first"
inputs = [{ source = "generated/input.txt", target = "input.txt" }]
[tests.second]
design = "main"
source = "tests/second.act"
top = "second"
sim_timeout = "`+timeout+`"
`, 0644)
	writeTestFile(t, filepath.Join(project, "tests/first.act"), "", 0644)
	writeTestFile(t, filepath.Join(project, "tests/second.act"), "", 0644)
	writeTestFile(t, filepath.Join(project, "generated/input.txt"), "input\n", 0644)
	return project
}

func writeExecutionMock(t *testing.T, root string) string {
	t.Helper()
	act := filepath.Join(root, "act")
	if err := os.MkdirAll(filepath.Join(act, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(act, "bin", "actsim"), `#!/bin/bash
set -eu
top=${!#}
printf '[0] <mock> ACT_TEST_PASS\n'
case "${MODE:-pass}" in
	hold)
		if [ "$top" = second ]; then
			printf 'ready\n' > "$READY"
			printf '%s\n' "$$" > "$READY.pid"
			while [ ! -e "$RELEASE" ]; do sleep 0.02; done
		fi ;;
	publishpass)
		if [ "$top" = second ]; then
			for start in "$TMPDIR"/aak-plan-*/aak-run-0.simulation.start; do
				chmod 500 "$(dirname "$start")"
			done
		fi ;;
	publishfail)
		if [ "$top" = second ]; then
			for start in "$TMPDIR"/aak-plan-*/aak-run-0.simulation.start; do
				chmod 500 "$(dirname "$start")"
			done
			printf 'TOOL_FAILED_7\n'
			exit 7
		fi ;;
	orphan)
		if [ "$top" = second ]; then
			( trap '' TERM; printf '%s\n' "$BASHPID" > "$READY.pid"; exec sleep 30 ) </dev/null >/dev/null 2>&1 &
			while [ ! -s "$READY.pid" ]; do sleep 0.01; done
		fi ;;
	fail)
		if [ "$top" = second ]; then printf 'ASSERTION failed: mock bad result\n'; fi ;;
	flood)
		if [ "$top" = second ]; then head -c 16384 /dev/zero | tr '\000' x; fi ;;
	timer)
		if [ "$top" = second ]; then sleep 2; fi ;;
	stubborn)
		if [ "$top" = second ]; then trap '' TERM; sleep 5; fi ;;
	self124)
		exit 124 ;;
	selfkill)
		kill -KILL $$ ;;
	selfterm)
		kill -TERM $$ ;;
	selfint)
		kill -INT $$ ;;
	term0)
		trap 'exit 0' TERM
		if [ "$top" = second ]; then sleep 2 & wait; fi ;;
	term7)
		trap 'exit 7' TERM
		if [ "$top" = second ]; then sleep 2 & wait; fi ;;
esac
`, 0755)
	return act
}

func executionTestEnv(root, act, mode, ready, release string) []string {
	return append(os.Environ(), "ACT_HOME="+act, "ACT_STD_CMDLINE=",
		"XDG_CACHE_HOME="+filepath.Join(root, "cache"), "MODE="+mode,
		"READY="+ready, "RELEASE="+release)
}

func progressScanner(t *testing.T, pipe io.ReadCloser) *bufio.Scanner {
	t.Helper()
	if err := pipe.(*os.File).SetReadDeadline(time.Now().Add(cliTestLimit)); err != nil {
		t.Fatal(err)
	}
	return bufio.NewScanner(pipe)
}

func checkPassLog(t *testing.T, line, id string) string {
	t.Helper()
	prefix, suffix := id+": PASS (log: ", ")"
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, suffix) {
		t.Fatalf("unexpected success line: %q", line)
	}
	path := strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("PASS log %q: %v, %v", path, info, err)
	}
	return path
}

func TestExecutionLivePassBeforeLaterTestCompletes(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "live-human", "0")
	ready := filepath.Join(root, "ready")
	release := filepath.Join(root, "release")
	cmd := exec.Command(binary, "--timeout", "5s", "--project-dir", project, "test", "--all")
	cmd.Env = executionTestEnv(root, act, "hold", ready, release)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	wait := startTestCLI(t, cmd)
	lines := progressScanner(t, stdout)
	var first string
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), "first: PASS (log: ") {
			first = lines.Text()
			break
		}
	}
	if first == "" {
		t.Fatalf("output ended before first PASS: %v", lines.Err())
	}
	firstLog := checkPassLog(t, first, "first")
	if _, err := waitForFile(ready); err != nil {
		t.Fatalf("second test did not start: %v", err)
	}
	if _, err := os.Stat(release); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("second test unexpectedly completed before PASS was observed")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	passes := []string{first}
	for lines.Scan() {
		line := lines.Text()
		if strings.Contains(line, ": PASS (log: ") {
			passes = append(passes, line)
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	waitErr := wait()
	if waitErr != nil {
		t.Fatalf("human run failed: %v, stderr %s", waitErr, &stderr)
	}
	if len(passes) != 2 {
		t.Fatalf("expected one live line per pass, got %q", passes)
	}
	secondLog := checkPassLog(t, passes[1], "second")
	if firstLog == secondLog {
		t.Fatal("successful tests showed the same log path")
	}
	if strings.Contains(stderr.String(), ": PASS") || strings.Contains(stderr.String(), "aak: test") {
		t.Fatalf("human success was duplicated or diagnosed as failure: %s", &stderr)
	}
}

func TestExecutionJSONKeepsLivePassOffStdout(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "live-json", "0")
	ready := filepath.Join(root, "ready-json")
	release := filepath.Join(root, "release-json")
	output, err := os.Create(filepath.Join(root, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	cmd := exec.Command(binary, "--json", "--timeout", "5s", "--project-dir", project, "test", "--all")
	cmd.Env = executionTestEnv(root, act, "hold", ready, release)
	cmd.Stdout = output
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	wait := startTestCLI(t, cmd)
	lines := progressScanner(t, stderr)
	var diagnostics []string
	var first string
	var second string
	for lines.Scan() {
		line := lines.Text()
		diagnostics = append(diagnostics, line)
		if strings.HasPrefix(line, "first: PASS (log: ") {
			first = line
			if _, err := waitForFile(ready); err != nil {
				t.Fatalf("second test did not start: %v", err)
			}
			if info, err := output.Stat(); err != nil || info.Size() != 0 {
				t.Fatalf("JSON appeared before command completion: %v, %v", info, err)
			}
			if err := os.WriteFile(release, nil, 0600); err != nil {
				t.Fatal(err)
			}
		} else if strings.HasPrefix(line, "second: PASS (log: ") {
			second = line
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	waitErr := wait()
	if waitErr != nil {
		t.Fatalf("JSON run failed: %v, diagnostics %s", waitErr, strings.Join(diagnostics, "\n"))
	}
	if strings.Count(strings.Join(diagnostics, "\n"), ": PASS (log: ") != 2 {
		t.Fatalf("live PASS missing or repeated on stderr: %q", diagnostics)
	}
	checkPassLog(t, first, "first")
	checkPassLog(t, second, "second")
	if _, err := output.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	document := decodeExecutionDocument(t, data)
	if document.Status != commandSucceeded || document.Command != "test" || len(document.Tests) != 2 ||
		document.Tests[0].Status != testPassed || document.Tests[1].Status != testPassed {
		t.Fatalf("unexpected final JSON: %+v", document)
	}
}

func buildAAKForTest(t *testing.T, root string) string {
	t.Helper()
	binary := filepath.Join(root, "aak")
	cmd := exec.Command("go", "build", "-o", binary, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, output)
	}
	return binary
}

const cliTestLimit = 15 * time.Second

// AAK creates a separate process group for Make. Give each CLI a private
// session so the last-resort cleanup also finds those groups and orphans.
func startTestCLI(t *testing.T, cmd *exec.Cmd) func() error {
	t.Helper()
	const setChildSubreaper = 36
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, setChildSubreaper, 1, 0, 0, 0, 0); errno != 0 {
		t.Fatal(errno)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(cliTestLimit)
	// Start Wait only after live StdoutPipe/StderrPipe reads finish.
	var done chan error
	wait := func(limit time.Duration) (error, bool) {
		if done == nil {
			done = make(chan error, 1)
			go func() { done <- cmd.Wait() }()
		}
		timer := time.NewTimer(limit)
		defer timer.Stop()
		select {
		case err := <-done:
			return err, true
		case <-timer.C:
			return nil, false
		}
	}
	var waited bool
	t.Cleanup(func() {
		if waited && !t.Failed() {
			return
		}
		if !waited {
			_ = cmd.Process.Signal(os.Interrupt)
			_, waited = wait(4 * time.Second)
		}
		killTestSession(t, cmd.Process.Pid)
		if !waited {
			if _, ok := wait(2 * time.Second); !ok {
				t.Errorf("CLI Wait still blocked after killing session %d", cmd.Process.Pid)
			}
		}
	})
	return func() error {
		t.Helper()
		err, ok := wait(time.Until(deadline))
		if !ok {
			t.Fatalf("CLI exceeded independent %v test deadline", cliTestLimit)
		}
		waited = true
		return err
	}
}

func killTestSession(t *testing.T, leader int) {
	t.Helper()
	// Only reap descendants. The CLI itself belongs to exec.Cmd.Wait.
	for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Error(err)
			return
		}
		found := false
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid <= 0 {
				continue
			}
			sid, _, errno := syscall.Syscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
			if errno != 0 || sid != uintptr(leader) {
				continue
			}
			found = true
			_ = syscall.Kill(pid, syscall.SIGKILL)
			if pid != leader {
				_, _ = syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
			}
		}
		if !found {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("CLI session %d did not empty", leader)
			return
		}
	}
}

func runTestCLI(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	wait := startTestCLI(t, cmd)
	return wait()
}

func TestEarlyCLICleanupReapsOtherGroup(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "child")
	t.Run("return before Wait", func(t *testing.T) {
		// Bash job control puts the background child in its own group.
		cmd := exec.Command("bash", "-c", `
			set -m
			(trap '' INT TERM; echo "$BASHPID" > "$1"; exec sleep 25) &
			wait`, "bash", ready)
		startTestCLI(t, cmd)
		data, err := waitForFile(ready)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		if group, err := syscall.Getpgid(pid); err != nil || group == cmd.Process.Pid {
			t.Fatalf("expected separate group, got %d: %v", group, err)
		}
		// Exercise the same cleanup as a fatal assertion before Wait.
	})
	assertStopped(t, ready)
}

func runJSONCase(t *testing.T, binary, project, act, root, mode, limit string, args ...string) (executionDocument, string, int) {
	t.Helper()
	ready := filepath.Join(root, "ready-"+mode)
	release := filepath.Join(root, "release-"+mode)
	commandArgs := []string{"--json", "--timeout", "8s", "--project-dir", project}
	if limit != "" {
		commandArgs = append(commandArgs, "--sim-log-limit", limit)
	}
	commandArgs = append(commandArgs, args...)
	cmd := exec.Command(binary, commandArgs...)
	cmd.Env = executionTestEnv(root, act, mode, ready, release)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := runTestCLI(t, cmd)
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return decodeExecutionDocument(t, stdout.Bytes()), stderr.String(), code
}

func TestExecutionJSONFailureOutcomesAndDiagnostics(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	for _, tc := range []struct {
		name, timeout, mode, limit, code string
		minElapsed, maxElapsed           time.Duration
	}{
		{"simulation", "0", "fail", "", codeSimulationFailed, 0, 0},
		{"timeout-term", ".2s", "timer", "", codeSimulationFailed, 0, 2 * time.Second},
		{"timeout-kill", ".1s", "stubborn", "", codeSimulationFailed, 1500 * time.Millisecond, 5 * time.Second},
		{"timeout-term-child-exits-0", ".1s", "term0", "", codeSimulationFailed, 0, 2 * time.Second},
		{"timeout-term-child-exits-7", ".1s", "term7", "", codeSimulationFailed, 0, 2 * time.Second},
		{"self-124-timer-disabled", "0", "self124", "", codeSimulationFailed, 0, 2 * time.Second},
		{"self-124-timer-enabled", ".5s", "self124", "", codeSimulationFailed, 0, 2 * time.Second},
		{"self-sigkill", "0", "selfkill", "", codeSimulationFailed, 0, 2 * time.Second},
		{"self-sigterm", "0", "selfterm", "", codeSimulationFailed, 0, 2 * time.Second},
		{"self-sigint", "0", "selfint", "", codeSimulationFailed, 0, 2 * time.Second},
		{"log-limit", "0", "flood", "128", codeLogLimitExceeded, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := newJSONTestProject(t, root, "failure-"+tc.name, tc.timeout)
			started := time.Now()
			document, stderr, exit := runJSONCase(t, binary, project, act, root, tc.mode, tc.limit, "test", "second")
			elapsed := time.Since(started)
			if exit != 1 || document.Status != commandFailed || document.Error != nil || len(document.Tests) != 1 ||
				document.Tests[0].Status != testFailed || document.Tests[0].Error == nil || document.Tests[0].Error.Code != tc.code {
				t.Fatalf("exit %d, result %+v", exit, document)
			}
			if document.Tests[0].LogPath == "" {
				t.Fatal("simulation failure did not include its actual log path")
			}
			if tc.mode == "selfterm" || tc.mode == "selfint" {
				want := "signal: terminated"
				if tc.mode == "selfint" {
					want = "signal: interrupt"
				}
				if !strings.Contains(document.Tests[0].Error.Message, want) {
					t.Fatalf("lost tool signal: %+v", document.Tests[0].Error)
				}
			}
			if strings.Count(stderr, "aak: test ") != 1 {
				t.Fatalf("AAK diagnostic missing or repeated: %s", stderr)
			}
			if tc.mode == "fail" && strings.Count(stderr, "ASSERTION failed: mock bad result") != 1 {
				t.Fatalf("raw toolchain error missing or repeated: %s", stderr)
			}
			if tc.mode == "fail" && !strings.Contains(stderr, "make: ***") {
				t.Fatalf("raw GNU Make error was removed: %s", stderr)
			}
			if tc.minElapsed > 0 && elapsed < tc.minElapsed {
				t.Fatalf("kill-after elapsed %v, want at least %v", elapsed, tc.minElapsed)
			}
			if tc.maxElapsed > 0 && elapsed > tc.maxElapsed {
				t.Fatalf("simulation was not terminated within %v: %v", tc.maxElapsed, elapsed)
			}
			candidateForTimeout := tc.mode == "timer" || tc.mode == "stubborn" ||
				tc.mode == "term0" || tc.mode == "term7" || tc.mode == "self124" || tc.mode == "selfkill"
			if candidateForTimeout && !strings.Contains(stderr, "cannot be determined reliably") {
				t.Fatalf("uncertain timeout diagnostics lost their boundary: %s", stderr)
			}
		})
	}

	t.Run("input", func(t *testing.T) {
		project := newJSONTestProject(t, root, "failure-input", "0")
		if err := os.Remove(filepath.Join(project, "generated/input.txt")); err != nil {
			t.Fatal(err)
		}
		document, stderr, exit := runJSONCase(t, binary, project, act, root, "pass", "", "test", "first")
		if exit != 1 || document.Status != commandFailed || len(document.Tests) != 1 ||
			document.Tests[0].Status != testFailed || document.Tests[0].Error.Code != codeInputFailed ||
			document.Tests[0].LogPath != "" || strings.Contains(stderr, "(log:") {
			t.Fatalf("exit %d, result %+v, stderr %s", exit, document, stderr)
		}
	})

	t.Run("simulation commands preparation", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission-based read failure is not reliable as root")
		}
		project := newJSONTestProject(t, root, "failure-sim-commands", "0")
		configPath := filepath.Join(project, "aak.toml")
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatal(err)
		}
		updated := strings.Replace(string(data), "top = \"first\"", "top = \"first\"\nsim = \"tests/first.sim\"", 1)
		if updated == string(data) {
			t.Fatal("first test has no top to extend")
		}
		writeTestFile(t, configPath, updated, 0644)
		simFile := filepath.Join(project, "tests/first.sim")
		writeTestFile(t, simFile, "cycle\n", 0000)
		document, stderr, exit := runJSONCase(t, binary, project, act, root, "pass", "", "test", "first")
		if exit != 1 || document.Status != commandFailed || document.Error != nil ||
			len(document.Tests) != 1 || document.Tests[0].Status != testFailed ||
			document.Tests[0].Error == nil || document.Tests[0].Error.Code != codeInputFailed ||
			document.Tests[0].LogPath != "" || strings.Contains(stderr, "(log:") {
			t.Fatalf("exit %d, result %+v, stderr %s", exit, document, stderr)
		}
		if !strings.Contains(stderr, "simulation commands:") {
			t.Fatalf("command preparation failure lost its reason: %s", stderr)
		}
	})

	t.Run("first failure leaves later tests not run", func(t *testing.T) {
		project := newJSONTestProject(t, root, "first-failure", "0")
		config := filepath.Join(project, "aak.toml")
		data, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, config, string(data)+`
[tests.third]
design = "main"
source = "tests/third.act"
`, 0644)
		writeTestFile(t, filepath.Join(project, "tests/third.act"), "", 0644)
		document, stderr, exit := runJSONCase(t, binary, project, act, root, "fail", "", "test", "--all")
		if exit != 1 || document.Status != commandFailed || document.Error != nil || len(document.Tests) != 3 ||
			document.Tests[0].Status != testPassed || document.Tests[1].Status != testFailed ||
			document.Tests[2].Status != testNotRun || document.Tests[2].Error != nil {
			t.Fatalf("exit %d, ordered results %+v", exit, document)
		}
		if !strings.Contains(stderr, "first: PASS (log: ") || !strings.Contains(stderr, "aak: test failed: second ") {
			t.Fatalf("live pass or first failure missing: %s", stderr)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		project := newJSONTestProject(t, root, "cancel", "0")
		ready := filepath.Join(root, "ready-cancel")
		release := filepath.Join(root, "release-cancel")
		cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "--all")
		cmd.Env = executionTestEnv(root, act, "hold", ready, release)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		wait := startTestCLI(t, cmd)
		if _, err := waitForFile(ready + ".pid"); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		var exit *exec.ExitError
		if waitErr := wait(); !errors.As(waitErr, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("expected exit 1: %v", waitErr)
		}
		assertStopped(t, ready+".pid")
		document := decodeExecutionDocument(t, stdout.Bytes())
		if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeCancelled ||
			len(document.Tests) != 2 || document.Tests[0].Status != testPassed {
			t.Fatalf("unexpected cancel result: %+v, stderr %s", document, &stderr)
		}
		second := document.Tests[1]
		if second.Status != testFailed && second.Status != testCancelled && second.Status != testIncomplete {
			t.Fatalf("unexpected interrupted test: %+v", second)
		}
		if !strings.Contains(stderr.String(), "aak: test command failed: context canceled") ||
			!strings.Contains(stderr.String(), "aak: test "+string(second.Status)+": second ") {
			t.Fatalf("cancel diagnostics lost distinction: %s", &stderr)
		}
	})
}

func TestExecutionJSONSimUsesItsOwnCommandAndSelection(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "json-sim", "0")
	document, stderr, exit := runJSONCase(t, binary, project, act, root, "pass", "", "sim")
	if exit != 0 || document.Command != "sim" || document.Status != commandSucceeded ||
		len(document.Tests) != 1 || document.Tests[0].ID != "first" || document.Tests[0].Status != testPassed {
		t.Fatalf("exit %d, result %+v, stderr %s", exit, document, stderr)
	}
	if strings.Count(stderr, "first: PASS (log: ") != 1 {
		t.Fatalf("sim progress missing or repeated: %s", stderr)
	}
}

func TestExecutionJSONPassedTestsCanPrecedeControlFailure(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "control", "0")
	realMake, err := exec.LookPath("make")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "make-wrapper")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(bin, "make"), "#!/bin/sh\n"+realMake+" \"$@\"\nstatus=$?\n"+
		"if [ \"$status\" -eq 0 ]; then echo 'mock make control failure' >&2; exit 7; fi\nexit \"$status\"\n", 0755)
	ready := filepath.Join(root, "ready-control")
	release := filepath.Join(root, "release-control")
	cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "second")
	env := executionTestEnv(root, act, "pass", ready, release)
	for i := range env {
		if strings.HasPrefix(env[i], "PATH=") {
			env[i] = "PATH=" + bin + ":" + strings.TrimPrefix(env[i], "PATH=")
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runTestCLI(t, cmd); err == nil {
		t.Fatal("control failure reported command success")
	}
	document := decodeExecutionDocument(t, stdout.Bytes())
	if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeControlFailed ||
		len(document.Tests) != 1 || document.Tests[0].Status != testPassed {
		t.Fatalf("passed test or command error was changed: %+v", document)
	}
	if !strings.Contains(stderr.String(), "second: PASS (log: ") ||
		!strings.Contains(stderr.String(), "aak: test command failed:") {
		t.Fatalf("progress or command failure was lost: %s", &stderr)
	}
}

func TestExecutionJSONSuccessfulRunFailsWhenOutputFails(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "output-failure", "0")
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skip(err)
	}
	defer full.Close()
	cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "first")
	cmd.Env = executionTestEnv(root, act, "pass", "", "")
	cmd.Stdout = full
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := runTestCLI(t, cmd); err == nil {
		t.Fatal("unwritable result stdout reported success")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("output failure exit: %v", err)
	}
	if !strings.Contains(stderr.String(), "write execution result") {
		t.Fatalf("output failure was not reported: %s", &stderr)
	}
}

func TestExecutionMissingGroupResultStopsBeforeNextCombination(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "missing-group", "0")
	configPath := filepath.Join(project, "aak.toml")
	configured, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Index(string(configured), "[tests.second]")
	if cut < 0 {
		t.Fatal("test fixture has no second test")
	}
	writeTestFile(t, configPath, string(configured[:cut])+`
[designs.other]
source = "src/main.act"
top = "main"
flow = "chp"
sim_test = "other"
[tests.other]
design = "other"
source = "tests/other.act"
top = "other"
`, 0644)
	writeTestFile(t, filepath.Join(project, "tests/other.act"), "", 0644)
	realMake, err := exec.LookPath("make")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "missing-result-make")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(bin, "make"), "#!/bin/sh\n"+realMake+" \"$@\"\nstatus=$?\n"+
		"state=${MAKE_WRAPPER_STATE:?}\ncount=0\nif test -f \"$state\"; then count=$(cat \"$state\"); fi\n"+
		"if test \"$status\" -eq 0 && test \"$count\" -eq 0; then\n"+
		"  for arg do case \"$arg\" in */plan.mk) plan=$arg;; esac; done\n"+
		"  rm -f -- \"${plan%/*}/aak-run-0.simulation.result\"\n"+
		"fi\necho $((count+1)) > \"$state\"\nexit \"$status\"\n", 0755)
	statePath := filepath.Join(root, "make-count")
	cmd := exec.Command(binary, "--json", "--timeout", "10s", "--project-dir", project, "test", "--all")
	env := executionTestEnv(root, act, "pass", "", "")
	for i := range env {
		if strings.HasPrefix(env[i], "PATH=") {
			env[i] = "PATH=" + bin + ":" + strings.TrimPrefix(env[i], "PATH=")
		}
	}
	cmd.Env = append(env, "MAKE_WRAPPER_STATE="+statePath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runTestCLI(t, cmd); err == nil {
		t.Fatal("missing result reported success")
	}
	document := decodeExecutionDocument(t, stdout.Bytes())
	if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeControlFailed ||
		len(document.Tests) != 2 || document.Tests[0].ID != "first" ||
		document.Tests[0].Status != testIncomplete || document.Tests[0].Error.Code != codeMissingResult ||
		document.Tests[1].ID != "other" || document.Tests[1].Status != testNotRun {
		t.Fatalf("missing result continued execution: %+v", document)
	}
	count, err := os.ReadFile(statePath)
	if err != nil || strings.TrimSpace(string(count)) != "1" {
		t.Fatalf("next combination invoked Make: count %q, err %v", count, err)
	}
}

func TestExecutionTerminalPublishFailurePreservesReasonWithoutPass(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	for name, tc := range map[string]struct {
		mode, marker, helperDiagnostic string
		toolFailure                    bool
	}{
		"successful tool cannot publish pass": {"publishpass", "ACT_TEST_PASS", "record simulation result", false},
		"failed tool keeps its reason":        {"publishfail", "TOOL_FAILED_7", "exit status 7", true},
	} {
		t.Run(name, func(t *testing.T) {
			project := newJSONTestProject(t, root, "publish-"+tc.mode, "0")
			temp := filepath.Join(root, "tmp-"+tc.mode)
			if err := os.MkdirAll(temp, 0755); err != nil {
				t.Fatal(err)
			}
			defer func() {
				directories, _ := filepath.Glob(filepath.Join(temp, "aak-plan-*"))
				for _, directory := range directories {
					_ = os.Chmod(directory, 0700)
				}
			}()
			cmd := exec.Command(binary, "--json", "--timeout", "10s", "--project-dir", project, "test", "second")
			cmd.Env = append(executionTestEnv(root, act, tc.mode, "", ""), "TMPDIR="+temp)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := runTestCLI(t, cmd)
			if err == nil {
				t.Fatalf("terminal publish failure reported success: %s", &stdout)
			}
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
				t.Fatalf("terminal publish failure exit: %v", err)
			}
			document := decodeExecutionDocument(t, stdout.Bytes())
			if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeControlFailed ||
				len(document.Tests) != 1 || document.Tests[0].Status != testIncomplete ||
				document.Tests[0].Error == nil || document.Tests[0].Error.Code != codeMissingResult ||
				document.Tests[0].LogPath == "" {
				t.Fatalf("published failure changed evidence: %+v", document)
			}
			diagnostics := stderr.String()
			if strings.Contains(diagnostics, "second: PASS (log:") {
				t.Fatalf("PASS was printed without a published success terminal: %s", diagnostics)
			}
			if strings.Count(diagnostics, tc.marker) != 1 {
				t.Fatalf("tool output tail missing or repeated: %s", diagnostics)
			}
			if !strings.Contains(diagnostics, tc.helperDiagnostic) || !strings.Contains(diagnostics, "aak: test incomplete:") {
				t.Fatalf("known failure or incomplete diagnosis was lost: %s", diagnostics)
			}
			if tc.toolFailure && (!strings.Contains(diagnostics, "exit status 7 (log: ") || !strings.Contains(diagnostics, "TOOL_FAILED_7")) {
				t.Fatalf("actual tool failure reason was not retained: %s", diagnostics)
			}
		})
	}
}

func TestExecutionJSONBrokenStdoutPipeReturnsOutputFailure(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "broken-stdout", "0")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "first")
	cmd.Env = executionTestEnv(root, act, "pass", "", "")
	cmd.Stdout = writer
	defer writer.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	wait := startTestCLI(t, cmd)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	err = wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("closed stdout pipe did not produce exit 1: %v", err)
	}
	if !strings.Contains(stderr.String(), "write execution result") {
		t.Fatalf("closed stdout was not reported as result-write failure: %s", &stderr)
	}
}

func TestExecutionJSONBrokenStderrStillWritesResultAndCleansChildren(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "broken-stderr", "0")
	ready := filepath.Join(root, "orphan-ready")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "second")
	cmd.Env = executionTestEnv(root, act, "orphan", ready, "")
	cmd.Stderr = writer
	defer writer.Close()
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	wait := startTestCLI(t, cmd)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	pidData, err := waitForFile(ready + ".pid")
	if err != nil {
		t.Fatalf("orphan did not start: %v", err)
	}
	pid := strings.TrimSpace(string(pidData))
	err = wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("broken stderr bypassed supervision: %v", err)
	}
	document := decodeExecutionDocument(t, stdout.Bytes())
	if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeControlFailed {
		t.Fatalf("stdout result did not report command failure: %+v", document)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat("/proc/" + pid); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("supervised child %s survived broken stderr handling", pid)
		}
	}
}

func TestExecutionJSONTimeoutToolFailureIsSimulationFailed(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	act := writeExecutionMock(t, root)
	binary := buildAAKForTest(t, root)
	project := newJSONTestProject(t, root, "timeout-tool-failure", "0")
	wrapper := filepath.Join(root, "timeout-failure-bin")
	if err := os.MkdirAll(wrapper, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(wrapper, "timeout"), "#!/bin/sh\necho 'mock timeout execution failure' >&2\nexit 125\n", 0755)
	cmd := exec.Command(binary, "--json", "--timeout", "8s", "--project-dir", project, "test", "second")
	env := executionTestEnv(root, act, "pass", "", "")
	for i := range env {
		if strings.HasPrefix(env[i], "PATH=") {
			env[i] = "PATH=" + wrapper + ":" + strings.TrimPrefix(env[i], "PATH=")
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := runTestCLI(t, cmd)
	if err == nil {
		t.Fatal("GNU timeout failure reported success")
	}
	document := decodeExecutionDocument(t, stdout.Bytes())
	if document.Status != commandFailed || len(document.Tests) != 1 || document.Tests[0].Status != testFailed ||
		document.Tests[0].Error == nil || document.Tests[0].Error.Code != codeSimulationFailed {
		t.Fatalf("timeout tool failure was not simulation-failed: %+v", document)
	}
	if !strings.Contains(document.Tests[0].Error.Message, "125") {
		t.Fatalf("raw timeout tool status was lost: %s", document.Tests[0].Error.Message)
	}
}
