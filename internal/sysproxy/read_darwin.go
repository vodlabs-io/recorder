package sysproxy

import (
	"context"
	"os/exec"
	"time"
)

// read returns the proxy setting of the active network service. A proxy
// auto-config (PAC) script is not followed.
func read() (setting, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return setting{}, false
	}
	return parseScutil(string(out)), true
}
