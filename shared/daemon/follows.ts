import type { FollowsPage, FollowsResult } from "../types";
import { DaemonError } from "./connection";

// followsResult runs a platformlogin.follows request and returns what the
// import shows: the page, or the refusal with its code, which an exception
// would lose on its way to the desktop app's window. Errors that are not the
// daemon's answer are thrown.
export async function followsResult(run: () => Promise<FollowsPage>): Promise<FollowsResult> {
  try {
    return { ok: true, page: await run() };
  } catch (err) {
    if (!(err instanceof DaemonError)) throw err;
    return { ok: false, code: err.code, message: err.message };
  }
}
