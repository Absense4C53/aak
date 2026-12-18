package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func terminalFailure(status testStatus, code, message string) phaseOutcome {
	return phaseOutcome{Status: status, Error: &resultError{Code: code, Message: message}}
}

func TestObserveTestResultUsesRecordedFacts(t *testing.T) {
	t.Run("not run without an attempt", func(t *testing.T) {
		report := filepath.Join(t.TempDir(), "goal")
		result := testResult{}
		if err := observeTestResult(report, &result); err != nil {
			t.Fatal(err)
		}
		readTestRunPaths(report, &result)
		if result.Status != testNotRun || result.Error != nil || result.LogPath != "" {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("input failure does not need or use a log", func(t *testing.T) {
		report := filepath.Join(t.TempDir(), "goal")
		if err := recordPhaseStart(report, phaseInput); err != nil {
			t.Fatal(err)
		}
		if err := recordPhaseResult(report, phaseInput, terminalFailure(testFailed, codeInputFailed, "missing input")); err != nil {
			t.Fatal(err)
		}
		run := filepath.Join(t.TempDir(), "run.one")
		if err := os.Mkdir(run, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(run, "sim.log"), []byte("unrelated log\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(report+".run", []byte(run), 0600); err != nil {
			t.Fatal(err)
		}
		result := testResult{}
		if err := observeTestResult(report, &result); err != nil {
			t.Fatal(err)
		}
		readTestRunPaths(report, &result)
		if result.Status != testFailed || result.Error == nil || result.Error.Code != codeInputFailed {
			t.Fatalf("log existence changed the failure: %+v", result)
		}
		if result.LogPath != filepath.Join(run, "sim.log") {
			t.Fatalf("actual log was not reported: %q", result.LogPath)
		}
	})

	t.Run("log alone does not create an attempt", func(t *testing.T) {
		report := filepath.Join(t.TempDir(), "goal")
		run := filepath.Join(t.TempDir(), "run.one")
		if err := os.Mkdir(run, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(run, "sim.log"), []byte("old output\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(report+".run", []byte(run), 0600); err != nil {
			t.Fatal(err)
		}
		result := testResult{}
		if err := observeTestResult(report, &result); err != nil {
			t.Fatal(err)
		}
		readTestRunPaths(report, &result)
		if result.Status != testNotRun || result.Error != nil {
			t.Fatalf("log inferred an attempt: %+v", result)
		}
	})

	t.Run("started phase without terminal is incomplete", func(t *testing.T) {
		for _, phases := range [][]string{{phaseInput}, {phaseInput, phaseSimulation}} {
			t.Run(strings.Join(phases, "-"), func(t *testing.T) {
				report := filepath.Join(t.TempDir(), "goal")
				for _, phase := range phases {
					if err := recordPhaseStart(report, phase); err != nil {
						t.Fatal(err)
					}
				}
				if len(phases) == 2 {
					if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
						t.Fatal(err)
					}
				}
				result := testResult{}
				if err := observeTestResult(report, &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != testIncomplete || result.Error == nil || result.Error.Code != codeMissingResult {
					t.Fatalf("unexpected result: %+v", result)
				}
			})
		}
	})

	t.Run("terminal status and code are independent", func(t *testing.T) {
		for _, tc := range []struct {
			status testStatus
			code   string
		}{
			{testFailed, codeSimulationFailed},
			{testFailed, codeSimulationTimeout},
			{testFailed, codeLogLimitExceeded},
			{testCancelled, codeCancelled},
		} {
			report := filepath.Join(t.TempDir(), "goal")
			if err := recordPhaseStart(report, phaseInput); err != nil {
				t.Fatal(err)
			}
			if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
				t.Fatal(err)
			}
			if err := recordPhaseStart(report, phaseSimulation); err != nil {
				t.Fatal(err)
			}
			if err := recordPhaseResult(report, phaseSimulation, terminalFailure(tc.status, tc.code, "cause")); err != nil {
				t.Fatal(err)
			}
			result := testResult{}
			if err := observeTestResult(report, &result); err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.status || result.Error == nil || result.Error.Code != tc.code {
				t.Fatalf("unexpected result for %s/%s: %+v", tc.status, tc.code, result)
			}
		}
	})

	t.Run("corrupt terminal is incomplete, not a guessed failure", func(t *testing.T) {
		report := filepath.Join(t.TempDir(), "goal")
		if err := recordPhaseStart(report, phaseSimulation); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(phaseResultPath(report, phaseSimulation), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		result := testResult{}
		if err := observeTestResult(report, &result); err == nil {
			t.Fatal("corrupt terminal was accepted")
		}
		if result.Status != testIncomplete || result.Error == nil || result.Error.Code != codeInvalidResult {
			t.Fatalf("unexpected result: %+v", result)
		}
	})
}

func TestTerminalRecordIsImmutable(t *testing.T) {
	report := filepath.Join(t.TempDir(), "goal")
	first := terminalFailure(testFailed, codeSimulationTimeout, "simulation timed out")
	if err := recordPhaseStart(report, phaseSimulation); err != nil {
		t.Fatal(err)
	}
	if err := recordPhaseResult(report, phaseSimulation, first); err != nil {
		t.Fatal(err)
	}
	if err := recordPhaseResult(report, phaseSimulation, phaseOutcome{Status: testPassed}); err == nil {
		t.Fatal("second terminal replaced the first")
	}
	observed := testResult{}
	if err := observeTestResult(report, &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Status != testFailed || observed.Error == nil || observed.Error.Code != codeSimulationTimeout || observed.Error.Message != first.Error.Message {
		t.Fatalf("first terminal was changed: %+v", observed)
	}
}

func TestCommandResultOwnsOnlyCommandFailure(t *testing.T) {
	passed := testResult{ID: "a", Status: testPassed}
	failed := testResult{ID: "b", Status: testFailed, Error: &resultError{Code: codeSimulationTimeout, Message: "timed out"}}
	notRun := testResult{ID: "c", Status: testNotRun}

	t.Run("item failure is not copied to the command error", func(t *testing.T) {
		result := finishCommandResult(context.Background(), []testResult{passed, failed, notRun}, errors.New("exit status 2"))
		if result.Status != commandFailed || result.Error != nil {
			t.Fatalf("unexpected command result: %+v", result)
		}
	})

	t.Run("successful tests do not hide a control failure", func(t *testing.T) {
		result := finishCommandResult(context.Background(), []testResult{passed}, errors.New("make supervisor failed"))
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeControlFailed {
			t.Fatalf("unexpected command result: %+v", result)
		}
		if result.Tests[0].Status != testPassed {
			t.Fatal("command failure rewrote a passed test")
		}
	})

	t.Run("no test starts for a preparation failure", func(t *testing.T) {
		result := finishCommandResult(context.Background(), []testResult{notRun}, errors.New("build failed"))
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeControlFailed {
			t.Fatalf("unexpected command result: %+v", result)
		}
		if result.Tests[0].Status != testNotRun {
			t.Fatal("preparation failure created a failed test")
		}
	})

	t.Run("command deadline stays distinct from simulation timeout", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		cancelled := testResult{ID: "a", Status: testCancelled, Error: &resultError{Code: codeCancelled, Message: "context canceled"}}
		result := finishCommandResult(ctx, []testResult{cancelled}, errors.New("exit status 1"))
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeDeadlineExceeded {
			t.Fatalf("deadline was not a command error: %+v", result)
		}
		if !strings.Contains(result.Error.Message, "context deadline exceeded") {
			t.Fatalf("deadline lost its command-level cause: %s", result.Error.Message)
		}
		if result.Tests[0].Error.Code != codeCancelled {
			t.Fatalf("local suppression became a simulation timeout: %+v", result.Tests[0])
		}
	})

	t.Run("a terminal test failure is not overwritten by a later deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		result := finishCommandResult(ctx, []testResult{failed, notRun}, context.DeadlineExceeded)
		if result.Error != nil || result.Tests[0].Status != testFailed || result.Tests[0].Error.Code != codeSimulationTimeout {
			t.Fatalf("later cancellation replaced the terminal failure: %+v", result)
		}
	})
}
