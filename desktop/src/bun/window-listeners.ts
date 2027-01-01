// Electrobun's win.on() and view.on() add a listener to one global emitter, under
// "<event>-<id>", and offer no off(). A window's listeners therefore outlive it,
// and their closures keep the closed window, its view and whatever else they
// captured reachable for the life of the app. dropListenersOnClose removes them
// once the window has closed.

import Electrobun, { type BrowserView, type BrowserWindow } from "electrobun/main";

// The events Electrobun emits per window and per webview, by their emitter names.
const WINDOW_EVENTS = new Set(["close", "will-close", "resize", "move", "focus", "blur", "keyDown", "keyUp"]);
const VIEW_EVENTS = new Set([
  "will-navigate",
  "did-navigate",
  "did-navigate-in-page",
  "did-commit-navigation",
  "dom-ready",
  "new-window-open",
  "host-message",
  "download-started",
  "download-progress",
  "download-completed",
  "download-failed",
  "load-started",
  "load-committed",
  "load-finished",
]);

// listenerNames picks, from an emitter's event names, those of window winId's
// own events and of webview viewId's.
export function listenerNames(names: (string | symbol)[], winId: number, viewId?: number): string[] {
  const out: string[] = [];
  for (const name of names) {
    if (typeof name !== "string") continue;
    const dash = name.lastIndexOf("-");
    if (dash <= 0) continue;
    const event = name.slice(0, dash);
    const id = name.slice(dash + 1);
    if (id === String(winId) && WINDOW_EVENTS.has(event)) out.push(name);
    else if (viewId !== undefined && id === String(viewId) && VIEW_EVENTS.has(event)) out.push(name);
  }
  return out;
}

type Emitter = {
  eventNames(): (string | symbol)[];
  removeAllListeners(name: string): unknown;
};

// dropListenersOnClose removes win's and view's listeners once win closes. Call
// it right after building the window: the removal waits a turn, so every close
// listener, the app's own included, still runs.
export function dropListenersOnClose(
  win: BrowserWindow,
  view?: BrowserView,
  emitter: Emitter = Electrobun.events,
): void {
  const winId = win.id;
  const viewId = view?.id;
  win.on("close", () => {
    setTimeout(() => {
      for (const name of listenerNames(emitter.eventNames(), winId, viewId)) emitter.removeAllListeners(name);
    }, 0);
  });
}
