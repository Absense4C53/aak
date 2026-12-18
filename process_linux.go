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

// supervise owns the command's pipes. It can wait for the command independently
// of output EOF, and can close its readers even if an escaped process holds a
// writer. A simulation timer shares the outer Make process group.
func supervise(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer, group bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if group {
		// Linux reparents orphaned grandchildren to this CLI so it can reap
		// them after stopping the group instead of leaving them to PID 1.
		const setChildSubreaper = 36
		if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, setChildSubreaper, 1, 0, 0, 0, 0); err != 0 {
			return fmt.Errorf("enable child reaping: %w", err)
		}
	}
	out, outWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer out.Close()
	defer outWrite.Close()
	errOut := out
	cmd.Stdout, cmd.Stderr = outWrite, outWrite
	if group {
		errRead, errWrite, err := os.Pipe()
		if err != nil {
			return err
		}
		defer errRead.Close()
		defer errWrite.Close()
		errOut, cmd.Stderr = errRead, errWrite
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	outWrite.Close()
	if group {
		cmd.Stderr.(*os.File).Close()
	}

	// Keep the exited leader waitable until group signaling is complete so its
	// PID cannot be recycled as an unrelated process group ID.
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = waitWithoutReaping(cmd.Process.Pid)
		close(exited)
	}()

	var copies sync.WaitGroup
	var outputLock sync.Mutex
	var writing int32
	copyErr := make(chan error, 2)
	copyOutput := func(dst io.Writer, src *os.File) {
		defer copies.Done()
		_, err := io.Copy(serialWriter{dst, &outputLock, &writing}, src)
		if err != nil {
			copyErr <- err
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

	var cause error
	select {
	case <-ctx.Done():
		cause = ctx.Err()
	case cause = <-copyErr:
	case <-exited:
		cause = waitErr
		if cause == nil {
			// A copy can be waiting for the sink, even with all pipe writers
			// closed. Allow one bounded extension for queued or active writes.
			waitDrain := func(grace time.Duration) error {
				select {
				case <-drained:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				case err := <-copyErr:
					return err
				case <-time.After(grace):
					return errOutputDrain
				}
			}
			cause = waitDrain(outputGrace)
			if cause == errOutputDrain && atomic.LoadInt32(&writing) > 0 {
				cause = waitDrain(drainLimit - outputGrace)
			}
		}
	}
	if cause == nil || cause == errOutputDrain {
		select {
		case cause = <-copyErr:
		default:
		}
	}

	pid := cmd.Process.Pid
	if group {
		pid = -pid
	}
	if group || cause != nil {
		termErr := syscall.Kill(pid, syscall.SIGTERM)
		if termErr == nil && cause != nil {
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
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH && cause == nil {
			cause = fmt.Errorf("terminate process group: %w", err)
		}
	}

	<-exited
	processErr := cmd.Wait()
	if group {
		if err := reapGroup(pid); cause == nil {
			cause = err
		}
	}
	select {
	case <-drained:
	case <-time.After(outputGrace):
		out.Close()
		errOut.Close()
	}
	// Cancellation must not replace a concrete failure that was already
	// observed (for example a log limit or a timer's exit status).
	if cause == nil && ctx.Err() != nil {
		return ctx.Err()
	}
	// Preserve a timer's failure status even if an orphan also holds its pipe.
	if cause == nil || (cause == errOutputDrain && processErr != nil) {
		return processErr
	}
	return cause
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

func waitWithoutReaping(pid int) error {
	var info [16]uint64 // Linux siginfo_t
	const pPID = 1
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch err {
		case 0:
			return nil
		case syscall.EINTR:
			continue
		default:
			return err
		}
	}
}
