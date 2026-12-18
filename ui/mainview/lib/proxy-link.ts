// Splitting a pasted proxy link into the Network screen's fields, as the
// daemon's appproxy.ParseLink does. The daemon checks the result again.

export type ProxyLink = { host: string; port: number; username: string; password: string }

// looksLikeProxyLink reports whether text typed into the Server field is a
// whole link rather than a host name.
export function looksLikeProxyLink(text: string): boolean {
  const t = text.trim()
  if (t.includes("://") || t.includes("@")) return true
  // host:port, or host:port:user:pass; a bare IPv6 address is neither.
  const parts = t.split(":")
  if (parts.length !== 2 && parts.length !== 4) return false
  return parts.every((p) => p !== "") && /^\d+$/.test(parts[1])
}

// parseProxyLink reads socks5://user:pass@host:port (also socks5h:// and
// socks://), user:pass@host:port, host:port, or host:port:user:pass.
export function parseProxyLink(raw: string): ProxyLink {
  const text = raw.trim()
  if (!text) throw new Error("Paste a proxy link.")
  const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(text)
  if (scheme) {
    if (!["socks5", "socks5h", "socks"].includes(scheme[1].toLowerCase())) {
      throw new Error(`${scheme[1]}:// isn't a SOCKS5 proxy.`)
    }
    return authority(text.slice(scheme[0].length))
  }
  if (text.includes("@") || text.startsWith("[")) return authority(text)
  const parts = text.split(":")
  if (parts.length === 2) return authority(text)
  if (parts.length === 4) {
    return { host: parts[0], port: port(parts[1]), username: parts[2], password: parts[3] }
  }
  throw new Error("That isn't a proxy link.")
}

function port(p: string): number {
  if (!/^\d+$/.test(p)) throw new Error(`"${p}" isn't a port.`)
  return Number(p)
}

// authority reads [user[:pass]@]host:port, with %-escapes in the login.
function authority(a: string): ProxyLink {
  let u: URL
  try {
    u = new URL("socks5://" + a.replace(/\/+$/, ""))
  } catch {
    throw new Error("That isn't a proxy link.")
  }
  if (u.pathname || u.search || u.hash) throw new Error("A proxy link has no path.")
  const decode = (s: string) => {
    try {
      return decodeURIComponent(s)
    } catch {
      return s
    }
  }
  return {
    host: decode(u.hostname).replace(/^\[|\]$/g, ""),
    port: u.port ? port(u.port) : 0,
    username: decode(u.username),
    password: decode(u.password),
  }
}
