// Keeps a window off the Windows taskbar and out of Alt+Tab.
//
// Electrobun creates every window with WS_EX_APPWINDOW, which puts a button on
// the taskbar for as long as the window is visible, however small it is, and
// has no option to leave it out. A tool window has no button. A BrowserWindow's
// `ptr` is the HWND (see win-window-icon.ts), so user32 can change the style.
//
// The taskbar takes a window in when it is shown, so call this while the window
// is still hidden. Best-effort: a stray button must never fail the caller.

import { dlopen, FFIType } from "bun:ffi";
import type { BrowserWindow } from "electrobun/main";

const GWL_EXSTYLE = -20;
const WS_EX_TOOLWINDOW = 0x00000080;
const WS_EX_APPWINDOW = 0x00040000;

const USER32 = {
  GetWindowLongW: { args: [FFIType.ptr, FFIType.i32], returns: FFIType.i32 },
  SetWindowLongW: { args: [FFIType.ptr, FFIType.i32, FFIType.i32], returns: FFIType.i32 },
} as const;

let user32: ReturnType<typeof dlopen<typeof USER32>>["symbols"] | undefined;

// keepOffTaskbar makes a hidden window a tool window; a no-op off Windows.
export function keepOffTaskbar(win: Pick<BrowserWindow, "ptr">): void {
  if (process.platform !== "win32" || !win.ptr) return;
  try {
    user32 ??= dlopen("user32.dll", USER32).symbols;
    const style = user32.GetWindowLongW(win.ptr, GWL_EXSTYLE);
    user32.SetWindowLongW(win.ptr, GWL_EXSTYLE, (style & ~WS_EX_APPWINDOW) | WS_EX_TOOLWINDOW);
  } catch (err) {
    console.warn(`win-taskbar: could not keep a window off the taskbar: ${err}`);
  }
}
