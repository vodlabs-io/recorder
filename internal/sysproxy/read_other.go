//go:build !windows && !darwin

package sysproxy

// read reports no system setting: elsewhere the environment variables are the
// system's proxy setting.
func read() (setting, bool) { return setting{}, false }
