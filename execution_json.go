package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const executionResultVersion = 1

// executionDocument is the public JSON contract. Internal testResult fields
// are mapped here without redetermining their status or error code.
type executionDocument struct {
	Version int             `json:"version"`
	Kind    string          `json:"kind"`
	Command string          `json:"command"`
	Status  commandStatus   `json:"status"`
	Error   *executionError `json:"error,omitempty"`
	Tests   []executionTest `json:"tests"`
}

type executionTest struct {
	ID      string          `json:"id"`
	Design  string          `json:"design"`
	Profile string          `json:"profile"`
	Status  testStatus      `json:"status"`
	Error   *executionError `json:"error,omitempty"`
	RunDir  string          `json:"run_dir,omitempty"`
	LogPath string          `json:"log_path,omitempty"`
}

type executionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func publicExecutionError(err *resultError) *executionError {
	if err == nil {
		return nil
	}
	return &executionError{Code: err.Code, Message: err.Message}
}

func buildExecutionDocument(command string, result *commandResult) (executionDocument, error) {
	document := executionDocument{
		Version: executionResultVersion,
		Kind:    "execution",
		Command: command,
		Tests:   make([]executionTest, 0),
	}
	if result == nil {
		return document, fmt.Errorf("missing execution result")
	}
	switch command {
	case "sim", "sim-prs", "test":
	default:
		return document, fmt.Errorf("unsupported execution command %q", command)
	}
	document.Status = result.Status
	document.Error = publicExecutionError(result.Error)
	if result.Error != nil && result.Error.Code == "" {
		return document, fmt.Errorf("command error has no code")
	}
	passed := 0
	for _, test := range result.Tests {
		switch test.Status {
		case testPassed:
			if test.Error != nil {
				return document, fmt.Errorf("passed test %q has an error", test.ID)
			}
			passed++
		case testNotRun:
			if test.Error != nil {
				return document, fmt.Errorf("not-run test %q has an error", test.ID)
			}
		case testFailed, testCancelled, testIncomplete:
			if test.Error == nil || test.Error.Code == "" {
				return document, fmt.Errorf("%s test %q has no error code", test.Status, test.ID)
			}
		default:
			return document, fmt.Errorf("test %q has unknown status %q", test.ID, test.Status)
		}
		document.Tests = append(document.Tests, executionTest{
			ID: test.ID, Design: test.Design, Profile: test.Profile,
			Status: test.Status, Error: publicExecutionError(test.Error),
			RunDir: test.RunDir, LogPath: test.LogPath,
		})
	}
	switch result.Status {
	case commandSucceeded:
		if result.Error != nil || passed != len(result.Tests) {
			return document, fmt.Errorf("successful command has a non-passing result")
		}
	case commandFailed:
		if result.Error == nil && passed == len(result.Tests) {
			return document, fmt.Errorf("failed command has neither a command nor a test error")
		}
	case commandInvalid:
		if result.Error == nil {
			return document, fmt.Errorf("invalid command has no error")
		}
	default:
		return document, fmt.Errorf("unknown command status %q", result.Status)
	}
	return document, nil
}

func writeExecutionJSON(dst io.Writer, command string, result *commandResult) error {
	document, err := buildExecutionDocument(command, result)
	if err != nil {
		return err
	}
	var output bytes.Buffer
	if err := json.NewEncoder(&output).Encode(document); err != nil {
		return err
	}
	written, err := dst.Write(output.Bytes())
	if err != nil {
		return err
	}
	if written != output.Len() {
		return io.ErrShortWrite
	}
	return nil
}
