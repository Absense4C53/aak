package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
			while [ ! -e "$RELEASE" ]; do sleep 0.02; done
		fi ;;
	fail)
		if [ "$top" = second ]; then printf 'ASSERTION failed: mock bad result\n'; fi ;;
	flood)
		if [ "$top" = second ]; then head -c 16384 /dev/zero | tr '\000' x; fi ;;
	timer)
		if [ "$top" = second ]; then sleep 2; fi ;;
esac
`, 0755)
	return act
}

func executionTestEnv(root, act, mode, ready, release string) []string {
	return append(os.Environ(), "ACT_HOME="+act, "ACT_STD_CMDLINE=",
		"XDG_CACHE_HOME="+filepath.Join(root, "cache"), "MODE="+mode,
		"READY="+ready, "RELEASE="+release)
}

func readCommandLines(reader io.Reader) (<-chan string, <-chan error) {
	lines := make(chan string, 16)
	done := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		done <- scanner.Err()
	}()
	return lines, done
}

func awaitPassLine(t *testing.T, lines <-chan string, id string) string {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("output ended before %s PASS", id)
			}
			if strings.HasPrefix(line, id+": PASS (log: ") && strings.HasSuffix(line, ")") {
				return line
			}
		case <-deadline:
			t.Fatalf("did not observe %s PASS while the command was running", id)
		}
	}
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
	cmd := exec.Command(binary, "--project-dir", project, "test", "--all")
	cmd.Env = executionTestEnv(root, act, "hold", ready, release)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines, scanErr := readCommandLines(stdout)
	first := awaitPassLine(t, lines, "first")
	firstLog := checkPassLog(t, first, "first")
	if _, err := waitForFile(ready); err != nil {
		cmd.Process.Kill()
		t.Fatalf("second test did not start: %v, stderr %s", err, &stderr)
	}
	if _, err := os.Stat(release); !errors.Is(err, os.ErrNotExist) {
		cmd.Process.Kill()
		t.Fatal("second test unexpectedly completed before PASS was observed")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	passes := []string{first}
	for line := range lines {
		if strings.Contains(line, ": PASS (log: ") {
			passes = append(passes, line)
		}
	}
	if err := <-scanErr; err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("human run failed: %v, stderr %s", err, &stderr)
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
	cmd := exec.Command(binary, "--json", "--project-dir", project, "test", "--all")
	cmd.Env = executionTestEnv(root, act, "hold", ready, release)
	cmd.Stdout = output
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines, scanErr := readCommandLines(stderr)
	var diagnostics []string
	var first string
	var second string
	for first == "" || second == "" {
		line, ok := <-lines
		if !ok {
			t.Fatalf("progress ended before both PASS lines; diagnostics %q", diagnostics)
		}
		diagnostics = append(diagnostics, line)
		if strings.HasPrefix(line, "first: PASS (log: ") {
			first = line
			if _, err := waitForFile(ready); err != nil {
				cmd.Process.Kill()
				t.Fatalf("second test did not start: %v", err)
			}
			if info, err := output.Stat(); err != nil || info.Size() != 0 {
				cmd.Process.Kill()
				t.Fatalf("JSON appeared before command completion: %v, %v", info, err)
			}
			if err := os.WriteFile(release, nil, 0600); err != nil {
				t.Fatal(err)
			}
		} else if strings.HasPrefix(line, "second: PASS (log: ") {
			second = line
		}
	}
	for range lines {
	}
	if err := <-scanErr; err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("JSON run failed: %v, diagnostics %s", err, strings.Join(diagnostics, "\n"))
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

func runJSONCase(t *testing.T, binary, project, act, root, mode, limit string, args ...string) (executionDocument, string, int) {
	t.Helper()
	ready := filepath.Join(root, "ready-"+mode)
	release := filepath.Join(root, "release-"+mode)
	commandArgs := []string{"--json", "--project-dir", project}
	if limit != "" {
		commandArgs = append(commandArgs, "--sim-log-limit", limit)
	}
	commandArgs = append(commandArgs, args...)
	cmd := exec.Command(binary, commandArgs...)
	cmd.Env = executionTestEnv(root, act, mode, ready, release)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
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
	}{
		{"simulation", "0", "fail", "", codeSimulationFailed},
		{"timeout", ".2s", "timer", "", codeSimulationTimeout},
		{"log-limit", "0", "flood", "128", codeLogLimitExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := newJSONTestProject(t, root, "failure-"+tc.name, tc.timeout)
			document, stderr, exit := runJSONCase(t, binary, project, act, root, tc.mode, tc.limit, "test", "second")
			if exit != 1 || document.Status != commandFailed || document.Error != nil || len(document.Tests) != 1 ||
				document.Tests[0].Status != testFailed || document.Tests[0].Error == nil || document.Tests[0].Error.Code != tc.code {
				t.Fatalf("exit %d, result %+v", exit, document)
			}
			if document.Tests[0].LogPath == "" {
				t.Fatal("simulation failure did not include its actual log path")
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
		cmd := exec.Command(binary, "--json", "--project-dir", project, "test", "second")
		cmd.Env = executionTestEnv(root, act, "hold", ready, release)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if _, err := waitForFile(ready); err != nil {
			cmd.Process.Kill()
			t.Fatal(err)
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err == nil {
			t.Fatal("cancelled command succeeded")
		}
		document := decodeExecutionDocument(t, stdout.Bytes())
		if document.Status != commandFailed || document.Error == nil || document.Error.Code != codeCancelled ||
			len(document.Tests) != 1 || document.Tests[0].Status != testCancelled {
			t.Fatalf("unexpected cancel result: %+v", document)
		}
		if !strings.Contains(stderr.String(), "aak: test command failed:") ||
			!strings.Contains(stderr.String(), "aak: test cancelled:") {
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
	cmd := exec.Command(binary, "--json", "--project-dir", project, "test", "second")
	env := executionTestEnv(root, act, "pass", ready, release)
	for i := range env {
		if strings.HasPrefix(env[i], "PATH=") {
			env[i] = "PATH=" + bin + ":" + strings.TrimPrefix(env[i], "PATH=")
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil {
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
	cmd := exec.Command(binary, "--json", "--project-dir", project, "test", "first")
	cmd.Env = executionTestEnv(root, act, "pass", "", "")
	cmd.Stdout = full
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("unwritable result stdout reported success")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("output failure exit: %v", err)
	}
	if !strings.Contains(stderr.String(), "write execution result") {
		t.Fatalf("output failure was not reported: %s", &stderr)
	}
}
