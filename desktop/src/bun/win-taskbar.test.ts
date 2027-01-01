import { describe, expect, test } from "bun:test";
import { dlopen, FFIType, ptr } from "bun:ffi";
import { keepOffTaskbar } from "./win-taskbar";

const GWL_EXSTYLE = -20;
const WS_EX_TOPMOST = 0x00000008;
const WS_EX_TOOLWINDOW = 0x00000080;
const WS_EX_APPWINDOW = 0x00040000;
const WS_POPUP = 0x80000000;

describe("keepOffTaskbar", () => {
  test.skipIf(process.platform !== "win32")("makes an app window a tool window, and nothing else", () => {
    const { symbols: user32 } = dlopen("user32.dll", {
      CreateWindowExW: {
        args: [
          FFIType.u32, FFIType.ptr, FFIType.ptr, FFIType.u32,
          FFIType.i32, FFIType.i32, FFIType.i32, FFIType.i32,
          FFIType.ptr, FFIType.ptr, FFIType.ptr, FFIType.ptr,
        ],
        returns: FFIType.ptr,
      },
      GetWindowLongW: { args: [FFIType.ptr, FFIType.i32], returns: FFIType.i32 },
      DestroyWindow: { args: [FFIType.ptr], returns: FFIType.i32 },
    });
    // A hidden window of a class every process has.
    const cls = Buffer.from("STATIC\0", "utf16le");
    const hwnd = user32.CreateWindowExW(
      WS_EX_APPWINDOW | WS_EX_TOPMOST, ptr(cls), null, WS_POPUP, 0, 0, 2, 2, null, null, null, null,
    );
    expect(hwnd).not.toBeNull();
    try {
      keepOffTaskbar({ ptr: hwnd! });
      expect(user32.GetWindowLongW(hwnd, GWL_EXSTYLE)).toBe(WS_EX_TOOLWINDOW | WS_EX_TOPMOST);
    } finally {
      user32.DestroyWindow(hwnd);
    }
  });

  test("ignores a window that is already gone", () => {
    expect(() => keepOffTaskbar({ ptr: null as never })).not.toThrow();
  });
});
