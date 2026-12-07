//go:build !darwin && !windows

package keepawake

// platformBlocker offers no way to hold off sleep: computers that record on
// Linux are mostly servers and containers, which don't sleep on their own,
// and Linux desktops share no one way to hold it off.
func platformBlocker() blocker { return nil }
