import { describe, expect, test } from "bun:test";
import { listenerNames } from "./window-listeners";

describe("listenerNames", () => {
  const names = [
    "close",
    "close-7",
    "resize-7",
    "move-7",
    "close-70",
    "did-navigate-12",
    "dom-ready-12",
    "host-message-12",
    "did-commit-navigation-12",
    "dom-ready-7",
    "did-navigate-120",
    "before-quit",
    "tray-clicked-7",
    Symbol("x"),
  ];

  test("takes the window's own events and its view's", () => {
    expect(listenerNames(names, 7, 12).sort()).toEqual(
      [
        "close-7",
        "resize-7",
        "move-7",
        "did-navigate-12",
        "dom-ready-12",
        "host-message-12",
        "did-commit-navigation-12",
      ].sort(),
    );
  });

  test("leaves other windows, views and global events alone", () => {
    const got = listenerNames(names, 7, 12);
    for (const keep of ["close", "close-70", "did-navigate-120", "dom-ready-7", "before-quit", "tray-clicked-7"]) {
      expect(got).not.toContain(keep);
    }
  });

  test("with no view, only the window's", () => {
    expect(listenerNames(names, 7).sort()).toEqual(["close-7", "move-7", "resize-7"]);
  });
});
