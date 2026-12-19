package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDiagnosticTestLog(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sim.log")
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func renderTestResult(result *commandResult) (string, string) {
	var stdout, stderr bytes.Buffer
	renderExecutionDiagnostics(&stderr, result)
	return stdout.String(), stderr.String()
}

func TestExecutionOutputSuccessAddsNoLatePass(t *testing.T) {
	logPath := writeDiagnosticTestLog(t, "successful ACT output\n")
	result := &commandResult{
		Status: commandSucceeded,
		Tests: []testResult{
			{ID: "first", Design: "main", Profile: "default", Status: testPassed, LogPath: logPath},
			{ID: "second", Design: "main", Profile: "default", Status: testPassed},
		},
	}
	stdout, stderr := renderTestResult(result)
	if stdout != "" {
		t.Fatalf("final diagnostics repeated live success output:\n%s", stdout)
	}
	if stderr != "" {
		t.Fatalf("success emitted failure output: %q", stderr)
	}
}

func TestExecutionOutputFailureHasOneBoundedTail(t *testing.T) {
	begin := "BEGINNING-MUST-NOT-APPEAR\n"
	end := "ACT-RAW-FAILURE\n"
	data := begin + strings.Repeat("x", diagnosticBytes) + end
	logPath := writeDiagnosticTestLog(t, data)
	tail, err := readDiagnosticTail(logPath, diagnosticBytes)
	if err != nil {
		t.Fatal(err)
	}
	result := &commandResult{
		Status: commandFailed,
		Tests: []testResult{{
			ID: "failing", Design: "main", Profile: "default", Status: testFailed,
			Error:   &resultError{Code: codeSimulationFailed, Message: "simulation reported an error"},
			LogPath: logPath, LogTail: tail,
		}},
	}
	_, stderr := renderTestResult(result)
	header := "aak: test failed: failing (design main, profile default): simulation reported an error (log: " + logPath + ")\n"
	if !strings.HasPrefix(stderr, header) {
		t.Fatalf("missing or repeated diagnosis:\n%s", stderr)
	}
	if strings.Count(stderr, "aak: test ") != 1 || strings.Count(stderr, "(log: ") != 1 {
		t.Fatalf("failure diagnostic was repeated:\n%s", stderr)
	}
	if strings.Contains(stderr, begin) {
		t.Fatal("diagnostic read more than the bounded tail")
	}
	if !strings.Contains(stderr, end) || !strings.HasSuffix(stderr, end+"\n") {
		t.Fatalf("raw toolchain tail was not preserved:\n%s", stderr)
	}
	if got := len(stderr) - len(header); got > diagnosticBytes+1 {
		t.Fatalf("tail is %d bytes after header, limit %d", got, diagnosticBytes)
	}
}

func TestExecutionOutputNoLogDoesNotInventOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result *commandResult
		want   string
	}{
		{
			name: "input",
			result: &commandResult{Status: commandFailed, Tests: []testResult{{
				ID: "bad-input", Design: "main", Profile: "default", Status: testFailed,
				Error: &resultError{Code: codeInputFailed, Message: "stage input: no such file"},
			}}},
			want: "aak: test failed: bad-input (design main, profile default): stage input: no such file\n",
		},
		{
			name:   "command",
			result: &commandResult{Status: commandFailed, Error: &resultError{Code: codeControlFailed, Message: "build command failed"}},
			want:   "aak: test command failed: build command failed\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := renderTestResult(tc.result)
			if stdout != "" || stderr != tc.want {
				t.Fatalf("stdout %q, stderr %q; want %q", stdout, stderr, tc.want)
			}
			if strings.Contains(stderr, "(log:") {
				t.Fatal("a failure without a log was given a log path")
			}
		})
	}
}

func TestExecutionOutputDistinguishesCommandCancellationAndIncomplete(t *testing.T) {
	logPath := writeDiagnosticTestLog(t, "partial simulator output\n")
	tail, err := readDiagnosticTail(logPath, diagnosticBytes)
	if err != nil {
		t.Fatal(err)
	}
	result := &commandResult{
		Status: commandFailed,
		Error:  &resultError{Code: codeDeadlineExceeded, Message: "context deadline exceeded"},
		Tests: []testResult{
			{ID: "running", Design: "main", Profile: "default", Status: testCancelled,
				Error: &resultError{Code: codeCancelled, Message: "context canceled"}, LogPath: logPath, LogTail: tail},
			{ID: "later", Design: "main", Profile: "default", Status: testNotRun},
			{ID: "unknown", Design: "main", Profile: "default", Status: testIncomplete,
				Error: &resultError{Code: codeMissingResult, Message: "test attempt has no terminal result"}},
		},
	}
	stdout, stderr := renderTestResult(result)
	if stdout != "" {
		t.Fatalf("non-passing tests were rendered as successes: %q", stdout)
	}
	if !strings.Contains(stderr, "aak: test command failed: context deadline exceeded\n") ||
		!strings.Contains(stderr, "aak: test cancelled: running (design main, profile default): context canceled (log: "+logPath+")\n") ||
		!strings.Contains(stderr, "aak: test incomplete: unknown (design main, profile default): test attempt has no terminal result\n") {
		t.Fatalf("statuses were not kept distinct:\n%s", stderr)
	}
	if strings.Contains(stderr, "later") || strings.Contains(stderr, "test failed:") {
		t.Fatalf("not-run or cancelled work was rendered as a failed test:\n%s", stderr)
	}
	if strings.Count(stderr, "partial simulator output") != 1 {
		t.Fatalf("cancelled log was not shown exactly once:\n%s", stderr)
	}
}

func TestExecutionOutputUsesTailCollectedBeforeLogRemoval(t *testing.T) {
	logPath := writeDiagnosticTestLog(t, "failure retained before cleanup\n")
	result := testResult{
		ID: "gone", Design: "main", Profile: "default", Status: testFailed,
		Error: &resultError{Code: codeSimulationFailed, Message: "simulation failed"}, LogPath: logPath,
	}
	readTestLogTail(&result)
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	_, stderr := renderTestResult(&commandResult{Status: commandFailed, Tests: []testResult{result}})
	if !strings.Contains(stderr, "failure retained before cleanup") {
		t.Fatalf("collected tail depended on the removed log: %s", stderr)
	}
}
