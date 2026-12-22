import type { ProxyField, ProxySaveResult, ProxyState } from "../types";
import { DaemonError } from "./connection";

const FIELDS: readonly string[] = ["host", "port", "username", "password"];

// proxySaveResult runs a proxy.set or proxy.forget request and returns what
// the form shows: the new state, or the message and field the daemon refused
// it with. Errors that are not the daemon's answer are thrown.
export async function proxySaveResult(
  run: () => Promise<ProxyState>,
): Promise<ProxySaveResult> {
  try {
    return { ok: true, state: await run() };
  } catch (err) {
    if (!(err instanceof DaemonError)) throw err;
    const field = err.field && FIELDS.includes(err.field) ? (err.field as ProxyField) : undefined;
    return { ok: false, field, message: err.message };
  }
}
