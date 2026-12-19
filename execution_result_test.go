package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
				if err := recordPhaseStart(report, phaseInput); err != nil {
					t.Fatal(err)
				}
				if len(phases) == 2 {
					if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
						t.Fatal(err)
					}
					if err := recordPhaseStart(report, phaseSimulation); err != nil {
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
		if err := recordPhaseStart(report, phaseInput); err != nil {
			t.Fatal(err)
		}
		if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
			t.Fatal(err)
		}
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
	if err := recordPhaseStart(report, phaseInput); err != nil {
		t.Fatal(err)
	}
	if err := recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed}); err != nil {
		t.Fatal(err)
	}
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
		result := finishCommandResult([]testResult{passed, failed, notRun}, errors.New("exit status 2"))
		if result.Status != commandFailed || result.Error != nil {
			t.Fatalf("unexpected command result: %+v", result)
		}
	})

	t.Run("successful tests do not hide a control failure", func(t *testing.T) {
		result := finishCommandResult([]testResult{passed}, errors.New("make supervisor failed"))
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeControlFailed {
			t.Fatalf("unexpected command result: %+v", result)
		}
		if result.Tests[0].Status != testPassed {
			t.Fatal("command failure rewrote a passed test")
		}
	})

	t.Run("no test starts for a preparation failure", func(t *testing.T) {
		result := finishCommandResult([]testResult{notRun}, errors.New("build failed"))
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeControlFailed {
			t.Fatalf("unexpected command result: %+v", result)
		}
		if result.Tests[0].Status != testNotRun {
			t.Fatal("preparation failure created a failed test")
		}
	})

	t.Run("command deadline stays distinct from simulation timeout", func(t *testing.T) {
		cancelled := testResult{ID: "a", Status: testCancelled, Error: &resultError{Code: codeCancelled, Message: "context canceled"}}
		result := finishCommandResult([]testResult{cancelled}, context.DeadlineExceeded)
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
		result := finishCommandResult([]testResult{failed, notRun}, context.DeadlineExceeded)
		if result.Error != nil || result.Tests[0].Status != testFailed || result.Tests[0].Error.Code != codeSimulationTimeout {
			t.Fatalf("later cancellation replaced the terminal failure: %+v", result)
		}
	})

	t.Run("a determined control error is not relabelled by a later context change", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		control := errors.New("stderr write failed")
		result := finishCommandResult([]testResult{{ID: "a", Status: testCancelled,
			Error: &resultError{Code: codeCancelled, Message: "context canceled"}}}, control)
		if result.Status != commandFailed || result.Error == nil || result.Error.Code != codeControlFailed ||
			result.Error.Message != control.Error() {
			t.Fatalf("later context state changed the established control error: %+v", result)
		}
		cancel()
		if result.Error.Code != codeControlFailed {
			t.Fatal("subsequent context changes altered a completed result")
		}
		_ = ctx
	})
}

func writeRawTestRecord(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMissingOrContradictoryEvidenceCannotPass(t *testing.T) {
	start := func(t *testing.T, report, phase string) {
		t.Helper()
		writeRawTestRecord(t, phaseStartPath(report, phase), "")
	}
	result := func(t *testing.T, report, phase, value string) {
		t.Helper()
		writeRawTestRecord(t, phaseResultPath(report, phase), value)
	}
	for name, setup := range map[string]func(*testing.T, string){
		"simulation result only": func(t *testing.T, report string) {
			result(t, report, phaseSimulation, `{"status":"passed"}`)
		},
		"input result without start": func(t *testing.T, report string) {
			result(t, report, phaseInput, `{"status":"passed"}`)
		},
		"simulation result without start": func(t *testing.T, report string) {
			start(t, report, phaseInput)
			result(t, report, phaseInput, `{"status":"passed"}`)
			result(t, report, phaseSimulation, `{"status":"passed"}`)
		},
		"simulation success after failed input": func(t *testing.T, report string) {
			start(t, report, phaseInput)
			result(t, report, phaseInput, `{"status":"failed","error":{"code":"input-failed","message":"bad input"}}`)
			start(t, report, phaseSimulation)
			result(t, report, phaseSimulation, `{"status":"passed"}`)
		},
		"simulation start without input result": func(t *testing.T, report string) {
			start(t, report, phaseInput)
			start(t, report, phaseSimulation)
		},
	} {
		t.Run(name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "goal")
			setup(t, report)
			observed := testResult{}
			observeErr := observeTestResult(report, &observed)
			if observed.Status != testIncomplete || observed.Error == nil || observed.Error.Code != codeInvalidResult {
				t.Fatalf("incomplete evidence became %+v", observed)
			}
			if observeErr == nil {
				t.Fatal("contradictory evidence did not fail observation")
			}
		})
	}

	report := filepath.Join(t.TempDir(), "goal")
	for _, phase := range []string{phaseInput, phaseSimulation} {
		start(t, report, phase)
	}
	result(t, report, phaseInput, `{"status":"passed"}`)
	result(t, report, phaseSimulation, `{"status":"passed"}`)
	observed := testResult{}
	if err := observeTestResult(report, &observed); err != nil || observed.Status != testPassed || observed.Error != nil {
		t.Fatalf("complete chain did not pass: %v, %+v", err, observed)
	}
}

func TestTerminalPublicationRequiresItsPhaseChain(t *testing.T) {
	for name, publish := range map[string]func(string) error{
		"input success": func(report string) error {
			return recordPhaseResult(report, phaseInput, phaseOutcome{Status: testPassed})
		},
		"input failure": func(report string) error {
			return recordPhaseResult(report, phaseInput, terminalFailure(testFailed, codeInputFailed, "bad input"))
		},
		"simulation start": func(report string) error {
			return recordPhaseStart(report, phaseSimulation)
		},
		"simulation success": func(report string) error {
			return recordPhaseResult(report, phaseSimulation, phaseOutcome{Status: testPassed})
		},
		"simulation failure": func(report string) error {
			return recordPhaseResult(report, phaseSimulation, terminalFailure(testFailed, codeSimulationFailed, "exit 7"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "goal")
			if err := publish(report); err == nil {
				t.Fatal("record without prerequisite evidence was accepted")
			}
			if _, statErr := os.Lstat(phaseResultPath(report, phaseSimulation)); statErr == nil {
				t.Fatal("refused simulation result left a terminal record")
			}
		})
	}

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
	if err := recordPhaseResult(report, phaseSimulation, terminalFailure(testFailed, codeSimulationFailed, "exit 7")); err != nil {
		t.Fatal(err)
	}
	observed := testResult{}
	if err := observeTestResult(report, &observed); err != nil || observed.Status != testFailed || observed.Error.Code != codeSimulationFailed {
		t.Fatalf("valid chain was refused: %v, %+v", err, observed)
	}
}
