package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type cancelingWriter struct {
	once   sync.Once
	cancel context.CancelFunc
	mu     sync.Mutex
	data   strings.Builder
	gate   <-chan struct{}
	done   chan struct{}
}

func (w *cancelingWriter) Write(p []byte) (int, error) {
	w.once.Do(w.cancel)
	if w.gate != nil {
		<-w.gate
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.data.Write(p)
	if w.done != nil {
		close(w.done)
	}
	return n, err
}

func (w *cancelingWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.data.String()
}

var errTestOutput = errors.New("test output sink failed")

type failingWriter struct {
	once sync.Once
	fail func()
}

func (w *failingWriter) Write([]byte) (int, error) {
	w.once.Do(w.fail)
	return 0, errTestOutput
}

func exitedWith(status syscall.WaitStatus, code int) bool {
	return status.Exited() && status.ExitStatus() == code
}

func TestSupervisorPreservesObservedFailureDuringDrainCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &cancelingWriter{cancel: cancel}
	cmd := exec.Command("sh", "-c", `(sleep 0.1; echo late) & exit 7`)
	result := superviseDetailed(ctx, cmd, writer, nil, false)
	var exitErr *exec.ExitError
	if !errors.As(result.err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("observed exit 7 was replaced: %v", result.err)
	}
	if result.cause != supervisionExited || !result.exitBeforeSignal || !exitedWith(result.exitStatus, 7) {
		t.Fatalf("observed exit was not retained: %+v", result)
	}
	if ctx.Err() == nil || writer.String() != "late\n" {
		t.Fatalf("cancellation/drain did not occur as arranged: ctx=%v output=%q", ctx.Err(), writer.String())
	}
}

func TestSupervisorKeepsCancellationWhenToolExitsAfterTERM(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command("sh", "-c", `trap 'exit 7' TERM; printf 'ready\n' > "$1"; while :; do :; done`, "sh", ready)
	done := make(chan supervisionResult, 1)
	go func() { done <- superviseDetailed(ctx, cmd, nil, nil, false) }()
	if _, err := waitForFile(ready); err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	var result supervisionResult
	select {
	case result = <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("cancelled process did not finish")
	}
	if !errors.Is(result.err, context.Canceled) || result.cause != supervisionContext || result.exitBeforeSignal {
		t.Fatalf("post-TERM exit was treated as independent: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("intervention result was not retained: %+v", result.finalStatus)
	}
}

func TestSupervisorDistinguishesSuccessfulExitFromDrainCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gate := make(chan struct{})
	writer := &cancelingWriter{cancel: cancel, gate: gate, done: make(chan struct{})}
	cmd := exec.Command("sh", "-c", `(sleep 0.1; echo late) & exit 0`)
	result := superviseDetailed(ctx, cmd, writer, nil, false)
	close(gate)
	<-writer.done
	if !errors.Is(result.err, context.Canceled) || result.cause != supervisionContext || !result.exitBeforeSignal {
		t.Fatalf("successful exit and drain cancellation were conflated: %+v", result)
	}
	if !exitedWith(result.exitStatus, 0) || !exitedWith(result.finalStatus, 0) {
		t.Fatalf("successful status was lost: %+v", result)
	}
}

func TestSupervisorDoesNotTreatPostInterventionExitAsToolFailure(t *testing.T) {
	ctx := context.Background()
	writer := &failingWriter{fail: func() {}}
	cmd := exec.Command("sh", "-c", `trap 'exit 7' TERM; printf 'trigger\n'; while :; do :; done`)
	result := superviseDetailed(ctx, cmd, writer, nil, false)
	if !errors.Is(result.err, errTestOutput) || result.cause != supervisionOutput || result.exitBeforeSignal {
		t.Fatalf("triggering output error was replaced: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("post-TERM tool status was not retained separately: %+v", result.finalStatus)
	}
}

func TestSupervisorOutputFailureAfterObservedExitPreservesExit(t *testing.T) {
	ctx := context.Background()
	writer := &failingWriter{fail: func() {}}
	cmd := exec.Command("sh", "-c", `(sleep 0.1; echo late) & exit 7`)
	result := superviseDetailed(ctx, cmd, writer, nil, false)
	var exitErr *exec.ExitError
	if !errors.As(result.err, &exitErr) || exitErr.ExitCode() != 7 || result.cause != supervisionExited || !result.exitBeforeSignal {
		t.Fatalf("later output error replaced observed exit: %+v", result)
	}
	if !errors.Is(result.secondary, errTestOutput) {
		t.Fatalf("secondary output error was lost: %v", result.secondary)
	}
}

func TestSupervisorLogLimitBeforeExitKeepsResourceFailure(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "sim.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command("sh", "-c", `trap 'exit 7' TERM; printf 'abcdef'; while :; do :; done`)
	result := superviseDetailed(context.Background(), cmd, &logLimitWriter{file: log, remaining: 1}, nil, false)
	if !errors.Is(result.err, errLogLimit) || result.cause != supervisionOutput || result.exitBeforeSignal {
		t.Fatalf("log limit did not remain the trigger: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("final status after log-limit termination was lost: %+v", result.finalStatus)
	}
}

func TestSupervisorLogLimitAfterObservedExitDoesNotReplaceExit(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "sim.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command("sh", "-c", `(sleep 0.1; printf 'abcdef') & exit 7`)
	result := superviseDetailed(context.Background(), cmd, &logLimitWriter{file: log, remaining: 1}, nil, false)
	var exitErr *exec.ExitError
	if !errors.As(result.err, &exitErr) || exitErr.ExitCode() != 7 || result.cause != supervisionExited ||
		!result.exitBeforeSignal || !errors.Is(result.secondary, errLogLimit) {
		t.Fatalf("late log limit replaced observed exit: %+v", result)
	}
}
