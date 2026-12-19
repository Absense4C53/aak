package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	return superviseDetailed(ctx, cmd, stdout, stderr, group).err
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

	// Keep the exited leader waitable until group signaling is complete so its
	// PID cannot be recycled as an unrelated process group ID. WNOWAIT also
	// exposes the real status before our cleanup signals can change it.
	events := make(chan supervisionEvent, 4)
	go func() {
		status, err := waitWithoutReaping(cmd.Process.Pid)
		events <- supervisionEvent{exit: true, status: status, err: err}
	}()

	var copies sync.WaitGroup
	var outputLock sync.Mutex
	var writing int32
	copyOutput := func(dst io.Writer, src *os.File) {
		defer copies.Done()
		_, err := io.Copy(serialWriter{dst, &outputLock, &writing}, src)
		if err != nil {
			events <- supervisionEvent{err: err}
		}
	}
	copies.Add(1)
	go copyOutput(stdout, out)
	if group {
		copies.Add(1)
		go copyOutput(stderr, errOut)
	}
	drained := make(chan struct{})
	go func() {
		copies.Wait()
		close(drained)
	}()

	var primary error
	var hasFailure bool
	var graceBeforeKill bool
	select {
	case event := <-events:
		if event.exit && ctx.Err() != nil {
			// The exit notice and a cancellation that can itself signal the
			// process group are both present. The exit is not independent
			// evidence; after entering the drain phase the ordering is clear.
			primary, hasFailure = ctx.Err(), true
			result.cause, graceBeforeKill = supervisionContext, true
		} else if event.exit {
			result.exitBeforeSignal = true
			result.exitStatus = event.status
			exitSucceeded := event.err == nil && result.exitStatus.Exited() && result.exitStatus.ExitStatus() == 0
			if event.err != nil {
				primary, hasFailure = event.err, true
			} else if !exitSucceeded {
				// The leader's own failure was observed before we sent any
				// termination signal. Retain it even if draining or cleanup
				// later produces another error.
				result.cause, hasFailure = supervisionExited, true
			}
			waitDrain := func(grace time.Duration) (error, supervisionCause) {
				select {
				case <-drained:
					return nil, supervisionExited
				case <-ctx.Done():
					select {
					case <-drained:
						return nil, supervisionExited
					default:
						return ctx.Err(), supervisionContext
					}
				case event := <-events:
					return event.err, supervisionOutput
				case <-time.After(grace):
					return errOutputDrain, supervisionDrain
				}
			}
			drainErr, drainCause := waitDrain(outputGrace)
			if drainErr == errOutputDrain && atomic.LoadInt32(&writing) > 0 {
				drainErr, drainCause = waitDrain(drainLimit - outputGrace)
			}
			if exitSucceeded {
				primary, result.cause = drainErr, drainCause
				hasFailure = drainErr != nil
			} else if drainErr != nil {
				// This event arrived after the independent failure. It may
				// control the bounded cleanup grace, but does not replace it.
				result.secondary = drainErr
			}
			graceBeforeKill = drainErr != nil
		} else {
			primary, hasFailure = event.err, true
			result.cause = supervisionOutput
			graceBeforeKill = true
		}
	case <-ctx.Done():
		// Once cancellation is the event we act on, any exit status produced
		// by the same group-wide signal is an outcome of that intervention.
		// Only an exit already consumed before this branch is independent.
		graceBeforeKill = true
		primary, hasFailure = ctx.Err(), true
		result.cause = supervisionContext
	}

	pid := cmd.Process.Pid
	if group {
		pid = -pid
	}
	if group || hasFailure {
		termErr := syscall.Kill(pid, syscall.SIGTERM)
		if termErr == nil && hasFailure {
			if group && graceBeforeKill {
				// The leader can exit before TERM-resistant descendants.
				time.Sleep(stopGrace)
			} else if !group && !result.exitBeforeSignal {
				timer := time.NewTimer(stopGrace)
				waiting := true
				for waiting {
					select {
					case event := <-events:
						waiting = !event.exit
					case <-timer.C:
						waiting = false
					}
				}
				timer.Stop()
			}
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH && !hasFailure {
			primary, hasFailure, result.cause = fmt.Errorf("terminate process group: %w", err), true, supervisionDrain
		}
	}

	processErr := cmd.Wait()
	if group {
		if err := reapGroup(pid); err != nil && !hasFailure {
			primary, hasFailure, result.cause = err, true, supervisionDrain
		}
	}
	select {
	case <-drained:
	case <-time.After(outputGrace):
		out.Close()
		errOut.Close()
	}
	if state, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
		result.finalStatus = state
	}
	if result.cause == supervisionExited && result.exitBeforeSignal && result.exitStatus.Signaled() {
		signal := result.exitStatus.Signal()
		if signal == syscall.SIGTERM || signal == syscall.SIGINT {
			// TERM/INT can be the cancellation delivered to this process group
			// as well as the tool's own choice. Without an observed ordering
			// that separates them, do not claim an independent tool failure.
			// The signal is observed; the context handler may simply not have
			// run yet when the child's notification won the race.
			if err := ctx.Err(); err != nil {
				primary = err
			} else {
				primary = fmt.Errorf("signal: %s: %w", signal, context.Canceled)
			}
			hasFailure, result.cause = true, supervisionContext
		}
	}
	switch {
	case hasFailure && result.cause == supervisionExited:
		if primary != nil {
			result.err = primary
		} else {
			result.err = processErr
		}
	case hasFailure:
		result.err = primary
	default:
		if processErr != nil {
			result.err = processErr
		}
	}
	if result.err == nil && hasFailure {
		result.err = errors.New("supervised process failed")
	}
	return result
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
	var info [16]uint64 // Linux siginfo_t
	const pPID = 1
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch err {
		case 0:
			// Linux siginfo_t: si_code is the low 32 bits of the second
			// word; the SIGCHLD union's si_status is the low 32 bits of the
			// fourth word on the supported 64-bit Linux layout.
			code := int32(uint32(info[1]))
			status := int32(uint32(info[3]))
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
