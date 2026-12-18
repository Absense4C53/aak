package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A test status describes the disposition of one attempt. Failure details are
// kept separately in Error so new causes do not add states to this set.
type testStatus string

const (
	testNotRun     testStatus = "not_run"
	testPassed     testStatus = "passed"
	testFailed     testStatus = "failed"
	testCancelled  testStatus = "cancelled"
	testIncomplete testStatus = "incomplete"
)

type resultError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *resultError) Error() string { return e.Message }

const (
	codeInputFailed       = "input-failed"
	codeSimulationFailed  = "simulation-failed"
	codeSimulationTimeout = "simulation-timeout"
	codeLogLimitExceeded  = "log-limit-exceeded"
	codeCancelled         = "cancelled"
	codeMissingResult     = "missing-result"
	codeInvalidResult     = "invalid-result"

	codeDeadlineExceeded     = "deadline-exceeded"
	codeControlFailed        = "control-failed"
	codeProjectUnavailable   = "project-unavailable"
	codeInvalidConfiguration = "invalid-configuration"
	codeInvalidSelection     = "invalid-selection"
)

type testResult struct {
	ID, Design, Profile string
	RunDir, LogPath     string
	Status              testStatus
	Error               *resultError
}

type commandStatus string

const (
	commandSucceeded commandStatus = "succeeded"
	commandFailed    commandStatus = "failed"
	commandInvalid   commandStatus = "invalid"
)

type commandResult struct {
	Status commandStatus
	Error  *resultError
	Tests  []testResult
}

func commandResultError(status commandStatus, code, message string) *commandResult {
	return &commandResult{
		Status: status,
		Error:  &resultError{Code: code, Message: message},
		Tests:  []testResult{},
	}
}

const (
	phaseInput      = "input"
	phaseSimulation = "simulation"
)

type phaseOutcome struct {
	Status testStatus   `json:"status"`
	Error  *resultError `json:"error,omitempty"`
}

func phaseStartPath(report, phase string) string {
	return report + "." + phase + ".start"
}

func phaseResultPath(report, phase string) string {
	return report + "." + phase + ".result"
}

// Publish a record without replacing one that already exists. The temporary
// name is in the same directory, and link makes publication atomic.
func publishPrivateRecord(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".aak-record-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Link(name, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("private record %s already exists", path)
		}
		return err
	}
	return nil
}

func recordPhaseStart(report, phase string) error {
	path := phaseStartPath(report, phase)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return file.Close()
}

func recordPhaseResult(report, phase string, outcome phaseOutcome) error {
	if outcome.Status != testPassed && outcome.Status != testFailed && outcome.Status != testCancelled {
		return fmt.Errorf("invalid terminal test status %q", outcome.Status)
	}
	if (outcome.Status == testPassed) != (outcome.Error == nil) {
		return errors.New("terminal test result and error do not agree")
	}
	if outcome.Error != nil && strings.TrimSpace(outcome.Error.Code) == "" {
		return errors.New("terminal test error requires a code")
	}
	data, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	return publishPrivateRecord(phaseResultPath(report, phase), append(data, '\n'))
}

func readPhaseResult(report, phase string) (phaseOutcome, bool, error) {
	var outcome phaseOutcome
	data, err := os.ReadFile(phaseResultPath(report, phase))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return outcome, false, nil
		}
		return outcome, false, err
	}
	if err := json.Unmarshal(data, &outcome); err != nil {
		return outcome, true, fmt.Errorf("read %s result: %w", phase, err)
	}
	if outcome.Status != testPassed && outcome.Status != testFailed && outcome.Status != testCancelled {
		return outcome, true, fmt.Errorf("invalid %s terminal status %q", phase, outcome.Status)
	}
	if (outcome.Status == testPassed) != (outcome.Error == nil) || outcome.Error != nil && strings.TrimSpace(outcome.Error.Code) == "" {
		return outcome, true, fmt.Errorf("inconsistent %s terminal result", phase)
	}
	return outcome, true, nil
}

func phaseStarted(report, phase string) (bool, error) {
	_, err := os.Lstat(phaseStartPath(report, phase))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func missingResultError() *resultError {
	return &resultError{Code: codeMissingResult, Message: "test attempt has no terminal result"}
}

// observeTestResult builds one test's public-internal disposition from facts
// written at the phase that owns them. Log existence is deliberately not part
// of this decision.
func observeTestResult(report string, result *testResult) error {
	result.Status = testNotRun
	result.Error = nil

	inputStarted, err := phaseStarted(report, phaseInput)
	if err != nil {
		result.Status, result.Error = testIncomplete, &resultError{Code: codeInvalidResult, Message: err.Error()}
		return err
	}
	simulationStarted, err := phaseStarted(report, phaseSimulation)
	if err != nil {
		result.Status, result.Error = testIncomplete, &resultError{Code: codeInvalidResult, Message: err.Error()}
		return err
	}
	input, inputDone, err := readPhaseResult(report, phaseInput)
	if err != nil {
		result.Status, result.Error = testIncomplete, &resultError{Code: codeInvalidResult, Message: err.Error()}
		return err
	}
	if inputDone {
		switch input.Status {
		case testFailed, testCancelled:
			result.Status, result.Error = input.Status, input.Error
			return nil
		case testPassed:
			// The simulation phase, if entered, owns the final disposition.
		}
	}
	simulation, simulationDone, err := readPhaseResult(report, phaseSimulation)
	if err != nil {
		result.Status, result.Error = testIncomplete, &resultError{Code: codeInvalidResult, Message: err.Error()}
		return err
	}
	if simulationDone {
		result.Status, result.Error = simulation.Status, simulation.Error
		return nil
	}
	if inputStarted || simulationStarted {
		result.Status, result.Error = testIncomplete, missingResultError()
	}
	return nil
}

func readTestRunPaths(report string, result *testResult) {
	result.RunDir, result.LogPath = "", ""
	data, err := os.ReadFile(report + ".run")
	if err != nil || len(data) == 0 {
		return
	}
	result.RunDir = string(data)
	log := filepath.Join(result.RunDir, "sim.log")
	if info, err := os.Lstat(log); err == nil && info.Mode().IsRegular() {
		result.LogPath = log
	}
}

func hasFailedTest(tests []testResult) bool {
	for _, test := range tests {
		if test.Status == testFailed {
			return true
		}
	}
	return false
}

func hasCancelledTest(tests []testResult) bool {
	for _, test := range tests {
		if test.Status == testCancelled {
			return true
		}
	}
	return false
}

func finishCommandResult(ctx context.Context, tests []testResult, executionErr error) *commandResult {
	result := &commandResult{Tests: tests, Status: commandSucceeded}
	if executionErr != nil {
		result.Status = commandFailed
		// A failed test already explains why execution stopped. Cancellation
		// needs a command-level error even when it cancelled a running attempt.
		if !hasFailedTest(tests) {
			code := codeControlFailed
			message := executionErr.Error()
			// Use the command's cancellation cause for a cancelled attempt.
			// A failure before any attempt (for example while locking) must
			// retain its own diagnostic, including the offending path.
			if ctxErr := ctx.Err(); ctxErr != nil && hasCancelledTest(tests) {
				message = ctxErr.Error()
			}
			if errors.Is(executionErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				code = codeDeadlineExceeded
			} else if errors.Is(executionErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				code = codeCancelled
			}
			result.Error = &resultError{Code: code, Message: message}
		}
	}
	for _, test := range tests {
		if test.Status != testPassed {
			result.Status = commandFailed
			break
		}
	}
	return result
}
