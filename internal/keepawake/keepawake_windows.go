//go:build windows

package keepawake

import (
	"errors"
	"runtime"
	"syscall"
)

// Execution state flags for SetThreadExecutionState.
const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

// kernel32.dll is one of Windows' known DLLs, which load from the system
// folder only.
var procSetThreadExecutionState = syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")

func platformBlocker() blocker { return &executionState{} }

// executionState tells Windows the system is in use, which holds off sleep
// for as long as the request stands. A request belongs to the thread that
// made it, so one goroutine, locked to its own thread, makes it and takes it
// back.
type executionState struct {
	quit chan struct{}
	done chan struct{}
}

func (e *executionState) start() error {
	if err := procSetThreadExecutionState.Find(); err != nil {
		return err
	}
	quit, done := make(chan struct{}), make(chan struct{})
	started := make(chan error, 1)
	go func() {
		// The thread is never unlocked, so it ends with this goroutine and
		// no other goroutine runs on it while the request stands.
		runtime.LockOSThread()
		defer close(done)
		if err := setThreadExecutionState(esContinuous | esSystemRequired); err != nil {
			started <- err
			return
		}
		started <- nil
		<-quit
		_ = setThreadExecutionState(esContinuous)
	}()
	if err := <-started; err != nil {
		<-done
		return err
	}
	e.quit, e.done = quit, done
	return nil
}

func (e *executionState) stop() {
	if e.quit == nil {
		return
	}
	close(e.quit)
	<-e.done
	e.quit, e.done = nil, nil
}

func setThreadExecutionState(flags uint32) error {
	r, _, err := procSetThreadExecutionState.Call(uintptr(flags))
	if r != 0 {
		return nil
	}
	if errno, ok := err.(syscall.Errno); ok && errno != 0 {
		return errno
	}
	return errors.New("SetThreadExecutionState failed")
}
