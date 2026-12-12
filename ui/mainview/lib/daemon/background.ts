// inBackground sends a request whose outcome the UI reads from the daemon's
// state, not from the reply. A refused or timed-out request leaves the row as
// it was, so the failure is only logged.
export function inBackground(request: Promise<unknown>): void {
  request.catch((err: unknown) => console.warn("Daemon request failed:", err));
}
