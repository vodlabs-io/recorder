import type { ProxyState } from "@/lib/daemon"

// The fields of Settings › Network's proxy form.
export type ProxyForm = {
  host: string
  port: string
  username: string
  // Typed by the user; untouched, the saved password is kept.
  password: string
  passwordTouched: boolean
}

export function formFrom(s: ProxyState): ProxyForm {
  return {
    host: s.host,
    port: s.port ? String(s.port) : "",
    username: s.username ?? "",
    password: "",
    passwordTouched: false,
  }
}

// formEdited reports whether the form differs from the saved setting s.
export function formEdited(f: ProxyForm, s: ProxyState): boolean {
  return (
    f.host.trim() !== s.host ||
    (Number(f.port) || 0) !== s.port ||
    f.username !== (s.username ?? "") ||
    f.passwordTouched
  )
}

// nextForm is the form once the saved setting moves from prev to next: the
// fields follow it, unless they hold edits not yet saved.
export function nextForm(f: ProxyForm | null, prev: ProxyState | null, next: ProxyState): ProxyForm {
  return f && prev && formEdited(f, prev) ? f : formFrom(next)
}
