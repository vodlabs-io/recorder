import { expect, test } from "bun:test";
import { signInWarning } from "./sign-in-warnings";

test("only platforms that turn accounts away warn before sign-in", () => {
  expect(signInWarning("bigo")?.title).toBe("Use a spare Bigo account");
  expect(signInWarning("twitch")).toBeNull();
});
