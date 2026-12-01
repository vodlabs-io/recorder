package vlcli

import (
	"testing"

	"github.com/vodlabs-io/recorder/internal/sharing"
)

func TestNotSharedReasonsCountsEachReason(t *testing.T) {
	vods := []sharing.VODShare{
		{State: sharing.StateNotShared, Reason: sharing.ReasonAdult},
		{State: sharing.StateNotShared, Reason: sharing.ReasonAdult},
		{State: sharing.OutcomeRefused, Reason: "removed"},
		{State: sharing.StateNotShared, Reason: sharing.ReasonExcluded},
		{State: sharing.OutcomeListed},
		{State: sharing.StatePreparing},
	}
	got := notSharedReasons(vods)
	want := "2 marked adult, 1 excluded, 1 removed"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if notSharedReasons(nil) != "" {
		t.Fatal("expected nothing for no VODs")
	}
}

func TestDescribeExclusions(t *testing.T) {
	got := describeExclusions([]sharing.Exclusion{
		{Kind: sharing.ExcludePlatform, Platform: "kick"},
		{Kind: sharing.ExcludeStreamer, Platform: "twitch", Username: "someone"},
		{Kind: sharing.ExcludeVOD, SessionID: "abc"},
	})
	if want := "platform kick, streamer twitch/someone, VOD abc"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
