//go:build darwin

package keepawake

import "os"

func platformBlocker() blocker {
	return &command{path: caffeinatePath, args: caffeinateArgs(os.Getpid())}
}
