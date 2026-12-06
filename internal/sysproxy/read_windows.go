package sysproxy

import "golang.org/x/sys/windows/registry"

// read returns the current user's proxy setting from the registry. A proxy
// auto-config (PAC) script is not followed.
func read() (setting, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return setting{}, false
	}
	defer k.Close()
	if enabled, _, err := k.GetIntegerValue("ProxyEnable"); err != nil || enabled == 0 {
		return setting{}, false
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return setting{}, false
	}
	override, _, _ := k.GetStringValue("ProxyOverride")
	return parseWinINet(server, override), true
}
