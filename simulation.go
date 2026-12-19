package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
)

const diagnosticBytes = 4096

var (
	errLogLimit = errors.New("simulation log size limit exceeded")
	simPass     = regexp.MustCompile(`(?m)^\[[[:blank:]\r\v\f]*[0-9]+\][[:blank:]\r\v\f]+<[^>\n]*>[[:blank:]\r\v\f]+ACT_TEST_PASS[[:blank:]\r\v\f]*$`)
	simFailure  = regexp.MustCompile(`ASSERTION failed:|Execution aborted\.|substituting .* model|add-dflow-inst`)
)

// runSimulation is the embedded Make recipe's private entry point. GNU timeout
// preserves SIM_TIMEOUT syntax and the per-simulation TERM-to-KILL interval.
// --foreground keeps its processes in the group owned by the outer CLI.
func runSimulation(args []string, report string) int {
	if report != "" {
		if startErr := recordPhaseStart(report, phaseSimulation); startErr != nil {
			fmt.Fprintf(os.Stderr, "aak: record simulation start: %v\n", startErr)
			return 1
		}
	}
	code, err := captureSimulation(args, report == "")
	if report != "" {
		outcome := phaseOutcome{Status: testPassed}
		if err != nil {
			outcome = phaseOutcome{
				Status: testFailed,
				Error:  &resultError{Code: code, Message: err.Error()},
			}
			if code == codeCancelled {
				outcome.Status = testCancelled
			}
		}
		if writeErr := recordPhaseResult(report, phaseSimulation, outcome); writeErr != nil {
			fmt.Fprintf(os.Stderr, "aak: record simulation result: %v\n", writeErr)
			// The terminal record remains untrusted and the CLI will classify
			// this attempt as incomplete. Preserve the actual tool failure for
			// the human, without printing the log tail a second time.
			if err != nil {
				writeSimulationFailure(err)
			}
			return 1
		}
	}
	if err != nil {
		return 1
	}
	return 0
}

func writeSimulationFailure(err error) {
	path, pathErr := filepath.Abs("sim.log")
	if pathErr == nil {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
			fmt.Fprintf(os.Stderr, "aak: %v (log: %s)\n", err, path)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "aak: %v\n", err)
}

func captureSimulation(args []string, diagnose bool) (string, error) {
	if len(args) < 3 {
		return codeSimulationFailed, simulationDiagnostic(diagnose, errors.New("invalid internal simulation arguments"))
	}
	limit, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || limit <= 0 {
		return codeSimulationFailed, simulationDiagnostic(diagnose, errors.New("invalid internal simulation log limit"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path, err := filepath.Abs("sim.log")
	if err != nil {
		return codeSimulationFailed, simulationDiagnostic(diagnose, fmt.Errorf("locate simulation log: %w", err))
	}
	log, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return codeSimulationFailed, simulationDiagnostic(diagnose, fmt.Errorf("create simulation log %s: %w", path, err))
	}
	defer log.Close()
	timerArgs := append([]string{"--foreground", "-k", "2s", "--", args[1]}, args[2:]...)
	cmd := exec.Command("timeout", timerArgs...)
	cmd.Stdin = os.Stdin
	err = supervise(ctx, cmd, &logLimitWriter{file: log, remaining: limit}, nil, false)
	if err == nil {
		err = simulationVerdict(ctx, log)
	}
	if err == nil {
		err = log.Close()
		if err == nil {
			return "", nil
		}
	}
	code := codeSimulationFailed
	var exitErr *exec.ExitError
	switch {
	case errors.Is(err, errLogLimit):
		code = codeLogLimitExceeded
		err = fmt.Errorf("%w (%d bytes)", err, limit)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = codeCancelled
	case errors.As(err, &exitErr):
		// GNU timeout returns 124 for its own timer, but also returns the
		// command's status unchanged for a voluntary exit 124. Its normal
		// exit 137 and a tool killed by SIGKILL have different wait states,
		// but neither state proves the original simulation limit expired.
		// Do not derive a more specific cause than the observed status.
		switch exitErr.ExitCode() {
		case 124:
			err = fmt.Errorf("simulation failed (exit status 124; whether SIM_TIMEOUT=%s expired cannot be determined reliably)", args[1])
		case 137:
			err = fmt.Errorf("simulation failed (exit status 137; whether SIM_TIMEOUT=%s killed the simulator cannot be determined reliably)", args[1])
		case -1:
			if status, ok := exitErr.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() && status.Signal() == syscall.SIGKILL {
				err = fmt.Errorf("simulation failed (killed by SIGKILL; whether SIM_TIMEOUT=%s expired cannot be determined reliably)", args[1])
			}
		}
	}
	if diagnose {
		fmt.Fprintf(os.Stderr, "aak: %v (log: %s)\n", err, path)
		_ = writeDiagnosticTail(os.Stderr, path, diagnosticBytes)
	}
	return code, err
}

func simulationDiagnostic(diagnose bool, err error) error {
	if diagnose {
		return simulationError(err)
	}
	return err
}

func simulationError(err error) error {
	fmt.Fprintf(os.Stderr, "aak: %v\n", err)
	return err
}

type logLimitWriter struct {
	file      *os.File
	remaining int64
}

func (w *logLimitWriter) Write(p []byte) (int, error) {
	over := int64(len(p)) > w.remaining
	if over {
		p = p[:w.remaining]
	}
	n, err := w.file.Write(p)
	w.remaining -= int64(n)
	if err == nil && over {
		err = errLogLimit
	}
	return n, err
}

func simulationVerdict(ctx context.Context, log *os.File) error {
	for _, check := range []struct {
		pattern *regexp.Regexp
		want    bool
		message string
	}{
		{simFailure, false, "simulation reported an error"},
		{simPass, true, "simulation produced no ACT_TEST_PASS marker"},
	} {
		if _, err := log.Seek(0, io.SeekStart); err != nil {
			return err
		}
		reader := &contextFileReader{ctx: ctx, file: log}
		matches := check.pattern.MatchReader(bufio.NewReader(reader))
		if reader.err != nil {
			return reader.err
		}
		if matches != check.want {
			return errors.New(check.message)
		}
	}
	return nil
}

// Preserve read errors for clients such as MatchReader that treat them as EOF.
type contextFileReader struct {
	ctx  context.Context
	file *os.File
	err  error
}

func (r *contextFileReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		r.err = err
		return 0, err
	}
	n, err := r.file.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}
