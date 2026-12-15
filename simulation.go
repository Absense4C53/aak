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
func runSimulation(args []string) int {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "aak: invalid internal simulation arguments")
		return 1
	}
	limit, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || limit <= 0 {
		fmt.Fprintln(os.Stderr, "aak: invalid internal simulation log limit")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path, err := filepath.Abs("sim.log")
	if err != nil {
		fmt.Fprintf(os.Stderr, "aak: locate simulation log: %v\n", err)
		return 1
	}
	log, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aak: create simulation log %s: %v\n", path, err)
		return 1
	}
	defer log.Close()
	timerArgs := append([]string{"--foreground", "-k", "2s", "--", args[1]}, args[2:]...)
	cmd := exec.Command("timeout", timerArgs...)
	cmd.Stdin = os.Stdin
	err = supervise(ctx, cmd, &logLimitWriter{file: log, remaining: limit}, nil, false)
	if err == nil {
		err = simulationVerdict(ctx, log)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		err = log.Close()
		if err == nil {
			return 0
		}
	}
	var exitErr *exec.ExitError
	switch {
	case errors.Is(err, errLogLimit):
		err = fmt.Errorf("%w (%d bytes)", err, limit)
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 124:
		err = fmt.Errorf("simulation timed out (SIM_TIMEOUT=%s, %v)", args[1], err)
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 137:
		err = fmt.Errorf("simulator killed (SIGKILL, possibly after SIM_TIMEOUT=%s)", args[1])
	}
	fmt.Fprintf(os.Stderr, "aak: %v (log: %s)\n", err, path)
	if _, seekErr := log.Seek(-diagnosticBytes, io.SeekEnd); seekErr != nil {
		_, seekErr = log.Seek(0, io.SeekStart)
		if seekErr != nil {
			return 1
		}
	}
	tail, _ := io.ReadAll(io.LimitReader(log, diagnosticBytes))
	if len(tail) > 0 {
		fmt.Fprintf(os.Stderr, "%s\n", tail)
	}
	return 1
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
		reader := &logReader{ctx: ctx, file: log}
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

// MatchReader treats read errors as EOF. Preserve errors from the log itself.
type logReader struct {
	ctx  context.Context
	file *os.File
	err  error
}

func (r *logReader) Read(p []byte) (int, error) {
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
