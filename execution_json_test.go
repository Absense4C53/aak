package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

type jsonErrorWriter struct{}

func (jsonErrorWriter) Write([]byte) (int, error) { return 0, errors.New("output closed") }

type shortJSONWriter struct{}

func (shortJSONWriter) Write(data []byte) (int, error) { return len(data) - 1, nil }

func decodeExecutionDocument(t *testing.T, data []byte) executionDocument {
	t.Helper()
	var document executionDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("decode execution JSON: %v\n%s", err, data)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("execution output has data after the object: %v", err)
	}
	return document
}

func TestExecutionJSONUsesInternalOutcomeWithoutInference(t *testing.T) {
	failed := testResult{
		ID: "second", Design: "main", Profile: "default", Status: testFailed,
		Error:  &resultError{Code: codeSimulationTimeout, Message: "wording is not the contract"},
		RunDir: "/actual/run", LogPath: "/actual/run/sim.log",
	}
	notRun := testResult{ID: "third", Design: "main", Profile: "default", Status: testNotRun}
	passed := testResult{ID: "first", Design: "main", Profile: "default", Status: testPassed, RunDir: "/first", LogPath: "/first/sim.log"}
	result := &commandResult{Status: commandFailed, Tests: []testResult{passed, failed, notRun}}
	document, err := buildExecutionDocument("test", result)
	if err != nil {
		t.Fatal(err)
	}
	if document.Version != 1 || document.Kind != "execution" || document.Command != "test" ||
		document.Status != commandFailed || document.Error != nil {
		t.Fatalf("unexpected envelope: %+v", document)
	}
	if len(document.Tests) != 3 || document.Tests[0].Status != testPassed ||
		document.Tests[1].Status != testFailed || document.Tests[1].Error.Code != codeSimulationTimeout ||
		document.Tests[2].Status != testNotRun || document.Tests[2].Error != nil {
		t.Fatalf("internal outcome was changed: %+v", document.Tests)
	}
	var encoded bytes.Buffer
	if err := json.NewEncoder(&encoded).Encode(document); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded.String(), `"error":null`) {
		t.Fatalf("absent errors were encoded as null: %s", encoded.String())
	}
	if strings.Contains(encoded.String(), `"message":"wording is not the contract"`) == false {
		t.Fatal("the internal message was not preserved for humans")
	}
}

func TestExecutionJSONKeepsCommandErrorSeparate(t *testing.T) {
	result := &commandResult{
		Status: commandFailed,
		Error:  &resultError{Code: codeDeadlineExceeded, Message: "context deadline exceeded"},
		Tests: []testResult{
			{ID: "one", Status: testPassed, Design: "main", Profile: "default"},
			{ID: "two", Status: testCancelled, Design: "main", Profile: "default",
				Error: &resultError{Code: codeCancelled, Message: "context canceled"}},
			{ID: "three", Status: testIncomplete, Design: "main", Profile: "default",
				Error: &resultError{Code: codeMissingResult, Message: "no terminal result"}},
			{ID: "four", Status: testNotRun, Design: "main", Profile: "default"},
		},
	}
	document, err := buildExecutionDocument("sim-prs", result)
	if err != nil {
		t.Fatal(err)
	}
	if document.Error == nil || document.Error.Code != codeDeadlineExceeded {
		t.Fatalf("command error missing: %+v", document)
	}
	if document.Tests[1].Error.Code != codeCancelled || document.Tests[2].Error.Code != codeMissingResult ||
		document.Tests[3].Error != nil {
		t.Fatalf("test/command errors were conflated: %+v", document.Tests)
	}
}

func TestExecutionJSONAllowsExtensibleErrorCodes(t *testing.T) {
	result := &commandResult{Status: commandFailed, Tests: []testResult{{
		ID: "one", Design: "d", Profile: "p", Status: testFailed,
		Error: &resultError{Code: "future-reason", Message: "new reason"},
	}}}
	document, err := buildExecutionDocument("sim", result)
	if err != nil || document.Tests[0].Error.Code != "future-reason" {
		t.Fatalf("new code rejected: %v, %+v", err, document)
	}
}

func TestExecutionJSONRejectsInconsistentInternalResults(t *testing.T) {
	errorResult := &resultError{Code: codeControlFailed, Message: "control failed"}
	for name, result := range map[string]*commandResult{
		"succeeded with failure":     {Status: commandSucceeded, Tests: []testResult{{Status: testFailed, Error: errorResult}}},
		"failed without explanation": {Status: commandFailed, Tests: []testResult{{Status: testPassed}}},
		"invalid without error":      {Status: commandInvalid, Tests: []testResult{}},
		"incomplete without error":   {Status: commandFailed, Tests: []testResult{{Status: testIncomplete}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := buildExecutionDocument("test", result); err == nil {
				t.Fatal("inconsistent result was published")
			}
		})
	}
}

func TestExecutionJSONWriteFailureIsAnError(t *testing.T) {
	result := &commandResult{Status: commandSucceeded, Tests: []testResult{{ID: "a", Status: testPassed}}}
	for name, writer := range map[string]io.Writer{"error": jsonErrorWriter{}, "short": shortJSONWriter{}} {
		t.Run(name, func(t *testing.T) {
			if err := writeExecutionJSON(writer, "test", result); err == nil {
				t.Fatal("failed output was accepted")
			}
		})
	}
}

func TestExecutionJSONInvalidConfigurationAndSelection(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		args   []string
		code   string
	}{
		"configuration": {"schema_version = 99\n", []string{"test"}, codeInvalidConfiguration},
		"selection":     {"schema_version = 1\n", []string{"test", "--all"}, codeInvalidSelection},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, "aak.toml"), tc.config, 0600)
			var out, diag bytes.Buffer
			args := append([]string{"--json", "--project-dir", root}, tc.args...)
			if code := run(args, nil, &out, &diag); code != 2 {
				t.Fatalf("exit %d, stderr %s", code, &diag)
			}
			document := decodeExecutionDocument(t, out.Bytes())
			if document.Status != commandInvalid || document.Error == nil || document.Error.Code != tc.code ||
				len(document.Tests) != 0 || document.Version != 1 || document.Kind != "execution" {
				t.Fatalf("unexpected invalid result: %+v", document)
			}
			if !strings.Contains(diag.String(), "aak: test command invalid:") {
				t.Fatalf("missing human diagnostic: %s", &diag)
			}
		})
	}
}

func TestExecutionJSONWriteFailureOverridesCommandExit(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "aak.toml"), "schema_version = 1\n", 0600)
	var diag bytes.Buffer
	code := run([]string{"--json", "--project-dir", root, "test", "--all"}, nil, jsonErrorWriter{}, &diag)
	if code != 1 || !strings.Contains(diag.String(), "write execution result") {
		t.Fatalf("output failure returned %d, diagnostic %s", code, &diag)
	}
}

func TestExecutionJSONEmptySelectionIsInvalidSelection(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "aak.toml"), "schema_version = 1\n", 0600)
	for _, option := range []string{"--design=", "--profile="} {
		var out, diag bytes.Buffer
		args := []string{option, "--json", "--project-dir", root, "sim"}
		if code := run(args, nil, &out, &diag); code != 2 {
			t.Fatalf("%s: exit %d, stderr %s", option, code, &diag)
		}
		document := decodeExecutionDocument(t, out.Bytes())
		if document.Status != commandInvalid || document.Error == nil || document.Error.Code != codeInvalidSelection ||
			len(document.Tests) != 0 {
			t.Fatalf("%s: unexpected result %+v", option, document)
		}
	}
}
