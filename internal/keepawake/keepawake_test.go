package keepawake

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

type fakeBlocker struct {
	starts, stops int
	err           error
}

func (f *fakeBlocker) start() error {
	f.starts++
	return f.err
}

func (f *fakeBlocker) stop() { f.stops++ }

type countingLogger struct{ warns int }

func (*countingLogger) Info(string, ...any)   {}
func (l *countingLogger) Warn(string, ...any) { l.warns++ }

func TestHoldKeepsAwakeUntilTheLastRelease(t *testing.T) {
	b := &fakeBlocker{}
	k := newKeeper(b, &countingLogger{})

	first := k.Hold()
	second := k.Hold()
	if b.starts != 1 {
		t.Fatalf("two holds started the blocker %d times, want 1", b.starts)
	}
	first()
	if b.stops != 0 {
		t.Fatal("released while a second recording still runs")
	}
	second()
	if b.stops != 1 {
		t.Fatalf("after the last release, stops = %d, want 1", b.stops)
	}

	// A recording that starts later keeps the computer awake again.
	k.Hold()()
	if b.starts != 2 || b.stops != 2 {
		t.Fatalf("starts, stops = %d, %d after a later hold; want 2, 2", b.starts, b.stops)
	}
}

func TestReleaseTwiceCountsOnce(t *testing.T) {
	b := &fakeBlocker{}
	k := newKeeper(b, &countingLogger{})

	first := k.Hold()
	second := k.Hold()
	first()
	first()
	if b.stops != 0 {
		t.Fatal("a repeated release dropped another recording's hold")
	}
	second()
	if b.stops != 1 {
		t.Fatalf("stops = %d, want 1", b.stops)
	}
}

func TestFailedStartIsReportedAndRetried(t *testing.T) {
	b := &fakeBlocker{err: errors.New("no")}
	l := &countingLogger{}
	k := newKeeper(b, l)

	k.Hold()()
	if l.warns != 1 {
		t.Fatalf("warns = %d, want 1", l.warns)
	}
	if b.stops != 0 {
		t.Fatal("stopped a blocker that never started")
	}

	b.err = nil
	k.Hold()()
	if b.starts != 2 || b.stops != 1 {
		t.Fatalf("starts, stops = %d, %d; want 2, 1", b.starts, b.stops)
	}
}

func TestNoBlockerDoesNothing(t *testing.T) {
	newKeeper(nil, &countingLogger{}).Hold()()
}

func TestConcurrentHoldsBalance(t *testing.T) {
	b := &fakeBlocker{}
	k := newKeeper(b, &countingLogger{})
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k.Hold()()
		}()
	}
	wg.Wait()
	if b.starts == 0 || b.starts != b.stops {
		t.Fatalf("starts, stops = %d, %d; want equal and above 0", b.starts, b.stops)
	}
	if k.holds != 0 || k.held {
		t.Fatalf("holds, held = %d, %v after every release", k.holds, k.held)
	}
}

func TestCaffeinateArgs(t *testing.T) {
	want := []string{"-i", "-w", "4242"}
	if got := caffeinateArgs(4242); !slices.Equal(got, want) {
		t.Fatalf("caffeinateArgs(4242) = %q, want %q", got, want)
	}
}

func TestCommandRunsUntilStopped(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep program to stand in for caffeinate")
	}
	c := &command{path: sleep, args: []string{"60"}}
	if err := c.start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	proc, done := c.cmd.Process, c.done
	select {
	case <-done:
		t.Fatal("the program exited before stop")
	default:
	}

	c.stop()
	select {
	case <-done:
	default:
		t.Fatal("stop returned before the program exited")
	}
	if err := proc.Signal(os.Kill); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("after stop, signalling the program gave %v, want it finished", err)
	}
	c.stop() // a second stop does nothing
}

func TestCommandThatCannotStart(t *testing.T) {
	c := &command{path: filepath.Join(t.TempDir(), "missing")}
	if err := c.start(); err == nil {
		t.Fatal("started a program that does not exist")
	}
	c.stop()
}
