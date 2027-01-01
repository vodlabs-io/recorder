import { afterEach, expect, spyOn, test } from "bun:test";
import { inBackground } from "./background";

const warn = spyOn(console, "warn").mockImplementation(() => {});
afterEach(() => warn.mockClear());

test("a refused request is logged, not left unhandled", async () => {
  let unhandled = false;
  const onUnhandled = () => {
    unhandled = true;
  };
  process.on("unhandledRejection", onUnhandled);
  inBackground(Promise.reject(new Error("recording already off")));
  await new Promise((r) => setTimeout(r, 0));
  process.off("unhandledRejection", onUnhandled);
  expect(unhandled).toBe(false);
  expect(warn).toHaveBeenCalledTimes(1);
});

test("a request that succeeds logs nothing", async () => {
  inBackground(Promise.resolve("ok"));
  await new Promise((r) => setTimeout(r, 0));
  expect(warn).not.toHaveBeenCalled();
});
