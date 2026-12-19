package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, syscall.EPIPE
}

func exitedWith(status syscall.WaitStatus, code int) bool {
	return status.Exited() && status.ExitStatus() == code
}

func TestWaitWithoutReaping(t *testing.T) {
	for _, script := range []string{"exit 0", "exit 7", "kill -TERM $$", "kill -INT $$"} {
		t.Run(script, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", script)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			before, err := waitWithoutReaping(cmd.Process.Pid)
			again, secondErr := waitWithoutReaping(cmd.Process.Pid)
			waitErr := cmd.Wait()
			if err != nil || secondErr != nil || cmd.ProcessState == nil || ctx.Err() != nil {
				t.Fatalf("waitid: %v, repeated: %v, Wait: %v, context: %v", err, secondErr, waitErr, ctx.Err())
			}
			if final := cmd.ProcessState.Sys().(syscall.WaitStatus); before != final || again != final {
				t.Fatalf("waitid got %#x then %#x, Wait got %#x", before, again, final)
			}
		})
	}
}

// The leader has already exited and every copy has finished before the
// consumer runs. A successful EOF on one pipe cannot hide the other's error.
func TestSupervisorCompletedCopies(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "sim.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	_, overflow := (&logLimitWriter{file: log, remaining: 1}).Write([]byte("ab"))
	if !errors.Is(overflow, errLogLimit) {
		t.Fatal(overflow)
	}
	for _, tc := range []struct {
		name   string
		status syscall.WaitStatus
		copies []error
		want   error
	}{
		{"both EOF", 0, []error{nil, nil}, nil},
		{"broken pipe last", 0, []error{nil, syscall.EPIPE}, syscall.EPIPE},
		{"broken pipe first", 0, []error{syscall.EPIPE, nil}, syscall.EPIPE},
		{"combined log overflow", 0, []error{overflow}, errLogLimit},
		{"failure then broken pipe", 7 << 8, []error{syscall.EPIPE}, syscall.EPIPE},
		{"failure then overflow", 7 << 8, []error{overflow}, errLogLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan supervisionEvent, len(tc.copies)+1)
			events <- supervisionEvent{exit: true, status: tc.status}
			for _, err := range tc.copies {
				events <- supervisionEvent{err: err}
			}
			result, pending := waitForProcess(context.Background(), events, len(tc.copies), new(int32), time.After)
			if !result.exitBeforeSignal || result.exitStatus != tc.status {
				t.Fatalf("lost exit: %+v", result)
			}
			if tc.status != 0 {
				if result.cause != supervisionExited || !errors.Is(result.secondary, tc.want) {
					t.Fatalf("later output error replaced exit or was lost: %+v", result)
				}
			} else if !errors.Is(result.err, tc.want) || (tc.want != nil && result.cause != supervisionOutput) ||
				(tc.want == nil && pending != 0) {
				t.Fatalf("copy results: %+v, outstanding %d", result, pending)
			}
		})
	}
}

func TestSupervisorCollectsPublishedCopiesAtDrainDeadline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		copies  []error
		want    error
		cause   supervisionCause
		pending int
	}{
		{"both published", []error{nil, nil}, nil, supervisionExited, 0},
		{"output failure published", []error{nil, syscall.EPIPE}, syscall.EPIPE, supervisionOutput, 0},
		{"one copy missing", []error{nil}, errOutputDrain, supervisionDrain, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan supervisionEvent, 3)
			events <- supervisionEvent{exit: true}
			after := func(d time.Duration) <-chan time.Time {
				if d != outputGrace {
					t.Fatalf("unexpected drain extension: %v", d)
				}
				for _, err := range tc.copies {
					events <- supervisionEvent{err: err}
				}
				ready := make(chan time.Time)
				close(ready)
				return ready
			}
			result, pending := waitForProcess(context.Background(), events, 2, new(int32), after)
			if !errors.Is(result.err, tc.want) || result.cause != tc.cause || pending != tc.pending {
				t.Fatalf("result %+v, outstanding %d", result, pending)
			}
		})
	}
}

func TestSupervisorExitAndCancellationReadyTogether(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, status := range []syscall.WaitStatus{0, 7 << 8, syscall.WaitStatus(syscall.SIGTERM), syscall.WaitStatus(syscall.SIGINT)} {
		events := make(chan supervisionEvent, 1)
		events <- supervisionEvent{exit: true, status: status}
		result, _ := waitForProcess(ctx, events, 1, new(int32), time.After)
		if !result.exitBeforeSignal || result.exitStatus != status {
			t.Fatalf("lost concurrent exit %#x: %+v", status, result)
		}
		if status == 0 {
			if result.cause != supervisionContext || !errors.Is(result.err, context.Canceled) {
				t.Fatalf("missed cancellation during drain: %+v", result)
			}
		} else if result.cause != supervisionExited || !errors.Is(result.secondary, context.Canceled) {
			t.Fatalf("lost failure or cancellation: %+v", result)
		}
		if !errors.Is(result.commandError(), context.Canceled) {
			t.Fatalf("command lost observed cancellation: %+v", result)
		}
	}
}

func TestSupervisorCancellationDuringDrain(t *testing.T) {
	for _, status := range []syscall.WaitStatus{0, 7 << 8, syscall.WaitStatus(syscall.SIGTERM)} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		events := make(chan supervisionEvent)
		done := make(chan supervisionResult, 1)
		go func() {
			result, _ := waitForProcess(ctx, events, 2, new(int32), time.After)
			done <- result
		}()
		// The second rendezvous proves the exit was handled and draining
		// started. The second pipe still owes a result when we cancel.
		for _, event := range []supervisionEvent{{exit: true, status: status}, {}} {
			select {
			case events <- event:
			case <-ctx.Done():
				cancel()
				t.Fatal("supervisor did not enter drain")
			}
		}
		cancel()
		select {
		case result := <-done:
			if !result.exitBeforeSignal || result.exitStatus != status {
				t.Fatalf("lost observed status %#x: %+v", status, result)
			}
			if status == 0 {
				if result.cause != supervisionContext || !errors.Is(result.err, context.Canceled) {
					t.Fatalf("missed drain cancellation: %+v", result)
				}
			} else if result.cause != supervisionExited || !errors.Is(result.secondary, context.Canceled) {
				t.Fatalf("cancellation replaced observed failure: %+v", result)
			}
		case <-time.After(time.Second):
			t.Fatal("drain did not stop")
		}
	}
}

func TestSupervisorCancellationTerminatesChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.Command("sh", "-c", `echo ready; exec sleep 8`)
	result := superviseDetailed(ctx, cmd, cancelOnWrite{cancel}, nil, false)
	if result.cause != supervisionContext || !errors.Is(result.err, context.Canceled) || result.exitBeforeSignal ||
		!result.finalStatus.Signaled() || result.finalStatus.Signal() != syscall.SIGTERM {
		t.Fatalf("expected cancellation followed by TERM: %+v", result)
	}
}

type cancelOnWrite struct{ cancel context.CancelFunc }

func (w cancelOnWrite) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func termExitChild(t *testing.T) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTermExitChild$")
	cmd.Env = append(cmd.Environ(), "AAK_TEST_TERM_EXIT_CHILD=1",
		"GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0")
	return cmd
}

func TestTermExitChild(t *testing.T) {
	if os.Getenv("AAK_TEST_TERM_EXIT_CHILD") != "1" {
		return
	}
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	// Announce readiness only once the handler is installed. The parent's
	// output writer triggers supervision, and only TERM can cause exit 7.
	if _, err := os.Stdout.WriteString("trigger\n"); err != nil {
		t.Fatal(err)
	}
	<-term
	os.Exit(7)
}

func TestSupervisorKeepsCancellationWhenToolExitsAfterTERM(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := superviseDetailed(ctx, termExitChild(t), cancelOnWrite{cancel}, nil, false)
	if !errors.Is(result.err, context.Canceled) || result.cause != supervisionContext || result.exitBeforeSignal {
		t.Fatalf("post-TERM exit was treated as independent: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("intervention result was not retained: %+v", result.finalStatus)
	}
}

func TestSupervisorDoesNotTreatPostInterventionExitAsToolFailure(t *testing.T) {
	result := superviseDetailed(context.Background(), termExitChild(t), failingWriter{}, nil, false)
	if !errors.Is(result.err, syscall.EPIPE) || result.cause != supervisionOutput || result.exitBeforeSignal {
		t.Fatalf("triggering output error was replaced: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("post-TERM tool status was not retained separately: %+v", result.finalStatus)
	}
}

func TestSupervisorLogLimitBeforeExitKeepsResourceFailure(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "sim.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := termExitChild(t)
	result := superviseDetailed(context.Background(), cmd, &logLimitWriter{file: log, remaining: 1}, nil, false)
	if !errors.Is(result.err, errLogLimit) || result.cause != supervisionOutput || result.exitBeforeSignal {
		t.Fatalf("log limit did not remain the trigger: %+v", result)
	}
	if !exitedWith(result.finalStatus, 7) {
		t.Fatalf("final status after log-limit termination was lost: %+v", result.finalStatus)
	}
}
