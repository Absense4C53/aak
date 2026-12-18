package main

import (
	"fmt"
	"io"
	"os"
)

// renderExecutionDiagnostics is the only rendering of AAK execution failures.
// Successful test progress is emitted by the Make recipe after the test's
// terminal record is published. Toolchain output reaches stderr separately.
func renderExecutionDiagnostics(stderr io.Writer, result *commandResult) {
	if result == nil {
		return
	}
	if result.Error != nil {
		label := "failed"
		if result.Status == commandInvalid {
			label = "invalid"
		}
		fmt.Fprintf(stderr, "aak: test command %s: %s\n", label, result.Error.Message)
	}
	seenLogs := make(map[string]bool)
	for _, test := range result.Tests {
		label := ""
		switch test.Status {
		case testFailed:
			label = "failed"
		case testCancelled:
			label = "cancelled"
		case testIncomplete:
			label = "incomplete"
		default:
			continue
		}
		message := ""
		if test.Error != nil {
			message = test.Error.Message
		}
		fmt.Fprintf(stderr, "aak: test %s: %s (design %s, profile %s): %s", label, test.ID, test.Design, test.Profile, message)
		if test.LogPath != "" {
			fmt.Fprintf(stderr, " (log: %s)", test.LogPath)
		}
		fmt.Fprintln(stderr)
		if test.LogPath == "" || seenLogs[test.LogPath] {
			continue
		}
		seenLogs[test.LogPath] = true
		_ = writeDiagnosticTail(stderr, test.LogPath, diagnosticBytes)
	}
}

// writeDiagnosticTail reads at most limit bytes from the end of an existing
// log. It never buffers the whole file.
func writeDiagnosticTail(dst io.Writer, path string, limit int64) error {
	if limit <= 0 {
		return nil
	}
	log, err := os.Open(path)
	if err != nil {
		return err
	}
	defer log.Close()
	info, err := log.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	offset := info.Size() - limit
	if offset < 0 {
		offset = 0
	}
	if _, err := log.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	written, err := io.Copy(dst, io.LimitReader(log, limit))
	if err != nil {
		return err
	}
	if written > 0 {
		_, err = fmt.Fprintln(dst)
	}
	return err
}
