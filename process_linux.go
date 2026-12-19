package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	outputGrace = 250 * time.Millisecond
	drainLimit  = 3 * time.Second
	stopGrace   = 2500 * time.Millisecond
)

var errOutputDrain = errors.New("output drain timed out after child exit")

type supervisionCause uint8

const (
	supervisionExited supervisionCause = iota
	supervisionContext
	supervisionOutput
	supervisionDrain
)

// supervisionResult keeps observations distinct from outcomes caused by our
// own cleanup signals. exitBeforeSignal is the status observed while the
// leader was still waitable and before any signal was sent by supervise.
type supervisionResult struct {
	err              error
	cause            supervisionCause
	secondary        error
	exitBeforeSignal bool
	exitStatus       syscall.WaitStatus
	finalStatus      syscall.WaitStatus
}

type supervisionEvent struct {
	exit   bool
	status syscall.WaitStatus
	err    error
}

// supervise owns the command's pipes. It can wait for the command independently
// of output EOF, and can close its readers even if an escaped process holds a
// writer. A simulation timer shares the outer Make process group.
func supervise(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer, group bool) error {
	result := superviseDetailed(ctx, cmd, stdout, stderr, group)
	if group {
		return result.commandError()
	}
	return result.err
}

func (r supervisionResult) commandError() error {
	// Group supervision owns the command interruption. Preserve its observation
	// even when an earlier nonzero exit remains the primary process error.
	if errors.Is(r.secondary, context.Canceled) || errors.Is(r.secondary, context.DeadlineExceeded) {
		return r.secondary
	}
	return r.err
}

func superviseDetailed(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer, group bool) supervisionResult {
	var result supervisionResult
	if err := ctx.Err(); err != nil {
		result.err, result.cause = err, supervisionContext
		return result
	}
	if group {
		// Linux reparents orphaned grandchildren to this CLI so it can reap
		// them after stopping the group instead of leaving them to PID 1.
		const setChildSubreaper = 36
		if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, setChildSubreaper, 1, 0, 0, 0, 0); err != 0 {
			result.err = fmt.Errorf("enable child reaping: %w", err)
			return result
		}
	}
	out, outWrite, err := os.Pipe()
	if err != nil {
		result.err = err
		return result
	}
	defer out.Close()
	defer outWrite.Close()
	errOut := out
	cmd.Stdout, cmd.Stderr = outWrite, outWrite
	if group {
		errRead, errWrite, err := os.Pipe()
		if err != nil {
			result.err = err
			return result
		}
		defer errRead.Close()
		defer errWrite.Close()
		errOut, cmd.Stderr = errRead, errWrite
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		result.err = err
		return result
	}
	outWrite.Close()
	if group {
		cmd.Stderr.(*os.File).Close()
	}

	// Each producer publishes exactly one result, even on successful EOF.
	// The buffer fits all results, including any sent after bounded cleanup.
	copies := 1
	if group {
		copies++
	}
	events := make(chan supervisionEvent, copies+1)

	// WNOWAIT keeps the leader PID reserved through group cleanup. Join
	// this observer before Wait, even if cancellation won the race.
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		status, err := waitWithoutReaping(cmd.Process.Pid)
		events <- supervisionEvent{exit: true, status: status, err: err}
	}()

	var outputLock sync.Mutex
	var writing int32
	copyOutput := func(dst io.Writer, src *os.File) {
		_, err := io.Copy(serialWriter{dst, &outputLock, &writing}, src)
		events <- supervisionEvent{err: err}
	}
	go copyOutput(stdout, out)
	if group {
		go copyOutput(stderr, errOut)
	}

	result, pending := waitForProcess(ctx, events, copies, &writing, time.After)
	pid := cmd.Process.Pid
	if group {
		pid = -pid
	}
	// A drain failure still calls for grace when a prior exit is primary.
	interrupted := result.err != nil || result.secondary != nil
	if group || interrupted {
		termErr := syscall.Kill(pid, syscall.SIGTERM)
		if termErr == nil && interrupted {
			if group {
				// The leader can exit before TERM-resistant descendants.
				time.Sleep(stopGrace)
			} else {
				select {
				case <-exited:
				case <-time.After(stopGrace):
				}
			}
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
			result.recordFailure(supervisionDrain, fmt.Errorf("terminate process group: %w", err))
		}
	}

	<-exited
	processErr := cmd.Wait()
	if cmd.ProcessState != nil {
		result.finalStatus, _ = cmd.ProcessState.Sys().(syscall.WaitStatus)
	}
	if result.cause == supervisionExited && result.err == nil {
		// Wait supplies the actual *exec.ExitError for an observed failure.
		result.err = processErr
	}
	if group {
		result.recordFailure(supervisionDrain, reapGroup(pid))
	}
	if pending > 0 {
		timer := time.NewTimer(outputGrace)
		defer timer.Stop()
		for pending > 0 {
			select {
			case event := <-events:
				pending--
				if !event.exit {
					result.recordFailure(supervisionOutput, event.err)
				}
			case <-timer.C:
				return result // deferred closes unblock pipe readers
			}
		}
	}
	return result
}

func (r *supervisionResult) recordFailure(cause supervisionCause, err error) {
	if err == nil {
		return
	}
	if r.err != nil || (r.exitBeforeSignal && r.exitStatus != 0) {
		if r.secondary == nil {
			r.secondary = err
		}
		return
	}
	r.cause, r.err = cause, err
}

// waitForProcess observes the leader and all copies in publication order.
// Only a failure may return with outstanding results. A nonzero leader status
// reserves the primary error for Wait, even if draining later fails.
func waitForProcess(ctx context.Context, events <-chan supervisionEvent, copies int, writing *int32, after func(time.Duration) <-chan time.Time) (supervisionResult, int) {
	var result supervisionResult
	pending := copies + 1
	var drain <-chan time.Time
	extended := false
wait:
	for pending > 0 {
		var event supervisionEvent
		select {
		case event = <-events:
		case <-ctx.Done():
			// Include results already published at the intervention boundary.
			select {
			case event = <-events:
			default:
				result.recordFailure(supervisionContext, ctx.Err())
				return result, pending
			}
		case <-drain:
			// The leader result has arrived. Collect any published copies
			// before deciding whether the remaining drain has timed out.
			for pending > 0 {
				select {
				case completed := <-events:
					pending--
					if completed.err != nil {
						result.recordFailure(supervisionOutput, completed.err)
						return result, pending
					}
				default:
					if !extended && atomic.LoadInt32(writing) > 0 {
						extended = true
						drain = after(drainLimit - outputGrace)
						continue wait
					}
					result.recordFailure(supervisionDrain, errOutputDrain)
					return result, pending
				}
			}
			return result, 0
		}
		pending--
		if !event.exit {
			if event.err != nil {
				result.recordFailure(supervisionOutput, event.err)
				return result, pending
			}
			continue
		}
		if event.err != nil {
			result.err = event.err
			return result, pending
		}
		result.exitBeforeSignal, result.exitStatus = true, event.status
		select {
		case <-ctx.Done():
			// Both observations are available before intervention. Retain
			// a concrete failure and record the request separately.
			result.recordFailure(supervisionContext, ctx.Err())
			return result, pending
		default:
		}
		drain = after(outputGrace)
	}
	return result, pending
}

func reapGroup(group int) error {
	deadline := time.Now().Add(outputGrace)
	for {
		pid, err := syscall.Wait4(group, nil, syscall.WNOHANG, nil)
		switch {
		case err == syscall.ECHILD:
			return nil
		case err == syscall.EINTR, pid > 0:
			continue
		case err != nil:
			return fmt.Errorf("reap process group: %w", err)
		case time.Now().After(deadline):
			return errors.New("process group did not exit after SIGKILL")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

type serialWriter struct {
	dst     io.Writer
	mu      *sync.Mutex
	writing *int32
}

func (w serialWriter) Write(p []byte) (int, error) {
	atomic.AddInt32(w.writing, 1)
	defer atomic.AddInt32(w.writing, -1)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dst.Write(p)
}

func waitWithoutReaping(pid int) (syscall.WaitStatus, error) {
	// Linux UAPI siginfo_t, SIGCHLD variant (see also Go's internal
	// syscall/unix.SiginfoChild). Native 32-bit fields avoid endian-dependent
	// half-word extraction. The union starts at pointer alignment after
	// signo, errno and code, with pid and uid preceding status.
	var info [128 / 4]int32
	const pidIndex = 2 + unsafe.Sizeof(uintptr(0))/4
	const statusIndex = pidIndex + 2
	const pPID = 1
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch err {
		case 0:
			code := info[2]
			switch runtime.GOARCH {
			case "mips", "mipsle", "mips64", "mips64le":
				code = info[1] // __ARCH_HAS_SWAPPED_SIGINFO
			}
			if info[0] != int32(syscall.SIGCHLD) || info[pidIndex] != int32(pid) {
				return 0, fmt.Errorf("unexpected waitid result: signal %d, pid %d", info[0], info[pidIndex])
			}
			status := info[statusIndex]
			switch code {
			case 1: // CLD_EXITED
				return syscall.WaitStatus(uint32(status) << 8), nil
			case 2: // CLD_KILLED
				return syscall.WaitStatus(uint32(status) & 0x7f), nil
			case 3: // CLD_DUMPED
				return syscall.WaitStatus((uint32(status) & 0x7f) | 0x80), nil
			default:
				return 0, fmt.Errorf("unsupported waitid status code %d", code)
			}
		case syscall.EINTR:
			continue
		default:
			return 0, err
		}
	}
}
