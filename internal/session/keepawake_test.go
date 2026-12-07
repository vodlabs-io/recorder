package session

import (
	"testing"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

type countingAwake struct{ holds, releases int }

func (c *countingAwake) Hold() func() {
	c.holds++
	return func() { c.releases++ }
}

func TestRecordingKeepsTheComputerAwake(t *testing.T) {
	r := testRegistry(t, fixedSampler{})
	awake := &countingAwake{}
	r.awake = awake

	release := r.holdAwake(vlconfig.SessionConfig{KeepAwake: true})
	if awake.holds != 1 {
		t.Fatalf("holds = %d when a session starts, want 1", awake.holds)
	}
	release()
	if awake.releases != 1 {
		t.Fatalf("releases = %d when the session ends, want 1", awake.releases)
	}

	r.holdAwake(vlconfig.SessionConfig{KeepAwake: false})()
	if awake.holds != 1 {
		t.Fatal("kept the computer awake with keep_awake off")
	}
}
