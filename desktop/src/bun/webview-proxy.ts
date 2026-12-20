// Gives the app's web views Recorder's proxy where the native wrapper can. On
// Windows the patched wrapper (patches/README.md) passes WebView2 the daemon's
// relay as a SOCKS5 proxy, which serves programs this user runs without a key.

import { dlopen, FFIType } from "bun:ffi";
import { dirname, join } from "node:path";
import type { GiveWindowsProxy } from "./proxy-gate";

// loadWindowsProxy returns the wrapper's setter, or null where windows can't
// be given a proxy.
export function loadWindowsProxy(): GiveWindowsProxy | null {
  if (process.platform !== "win32") return null;
  try {
    // Beside the app's own bun binary, in bin/.
    const lib = dlopen(join(dirname(process.execPath), "libNativeWrapper.dll"), {
      setWebviewProxyServer: { args: [FFIType.ptr], returns: FFIType.bool },
    });
    return (port) => {
      const server = port ? `socks5://127.0.0.1:${port}` : "";
      return lib.symbols.setWebviewProxyServer(Buffer.from(`${server}\0`, "utf8")) === true;
    };
  } catch (err) {
    console.error("[proxy] the app's windows can't be given the proxy:", err);
    return null;
  }
}
