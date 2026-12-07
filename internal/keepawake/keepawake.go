// Package keepawake stops the computer from falling asleep on its own while a
// recording runs. A sleeping computer records nothing: the stream is missed
// until it wakes, and the brief wakes a sleeping Mac makes for upkeep record a
// few seconds each, so the VOD comes out as many small parts.
//
// Only idle sleep is held off. Closing a laptop's lid or choosing Sleep still
// puts the computer to sleep, and the display can still turn off.
package keepawake

import (
	"os/exec"
	"strconv"
	"sync"
)

// Logger is the part of a logger that a Keeper writes to.
type Logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
}

// blocker holds off idle sleep from start until stop.
type blocker interface {
	start() error
	stop()
}

// Keeper keeps the computer awake while at least one hold is open.
type Keeper struct {
	mu     sync.Mutex
	holds  int
	held   bool // block started and has not been stopped since
	block  blocker
	logger Logger
}

// New returns a Keeper for this system. Where the system offers no way to
// hold off sleep, holds do nothing.
func New(logger Logger) *Keeper {
	return newKeeper(platformBlocker(), logger)
}

func newKeeper(b blocker, logger Logger) *Keeper {
	return &Keeper{block: b, logger: logger}
}

// Hold keeps the computer awake until release is called. Holds nest: the
// computer may sleep again once every hold is released. Calling a release
// again has no further effect.
func (k *Keeper) Hold() (release func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.holds++
	if k.holds == 1 && k.block != nil {
		if err := k.block.start(); err != nil {
			// Recording goes on; it only risks the gaps this package exists
			// to prevent. The next first hold tries again.
			k.logger.Warn("Could not keep the computer awake while recording", "error", err)
		} else {
			k.held = true
			k.logger.Info("Keeping the computer awake while recording")
		}
	}
	var once sync.Once
	return func() { once.Do(k.release) }
}

func (k *Keeper) release() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.holds--
	if k.holds == 0 && k.held {
		k.block.stop()
		k.held = false
		k.logger.Info("No recording running; the computer may sleep again")
	}
}

// caffeinatePath is macOS's own caffeinate tool, named in full so that a
// program of the same name elsewhere on PATH is never run.
const caffeinatePath = "/usr/bin/caffeinate"

// caffeinateArgs holds off idle sleep (-i) until process pid exits (-w), so
// the hold ends with the recorder even if it crashes before releasing it.
func caffeinateArgs(pid int) []string {
	return []string{"-i", "-w", strconv.Itoa(pid)}
}

// command holds off sleep by running a program that holds it off for as long
// as it runs, such as caffeinate.
type command struct {
	path string
	args []string
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *command) start() error {
	cmd := exec.Command(c.path, c.args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	c.cmd, c.done = cmd, done
	return nil
}

func (c *command) stop() {
	if c.cmd == nil {
		return
	}
	// The system drops the program's hold on sleep as soon as it exits.
	_ = c.cmd.Process.Kill()
	<-c.done
	c.cmd, c.done = nil, nil
}
