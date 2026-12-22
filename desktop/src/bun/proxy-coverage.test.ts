import { expect, test } from "bun:test";
import { readdirSync, readFileSync } from "fs";
import { join } from "path";

// Every request the app's own process makes to the internet goes through
// proxiedFetch, so it follows Recorder's proxy. This scan fails on a new
// client that would connect on its own.

const DIR = import.meta.dir;

// Each allowed use, by file and the text that must appear on its line.
const ALLOWED: [file: string, line: string][] = [
  // The gate itself.
  ["proxy-gate.ts", "fetch(url"],
  ["proxy-gate.ts", "async fetch(input"],
  // The dev server on 127.0.0.1.
  ["index.ts", "fetch(DEV_SERVER_URL)"],
  // Script injected into a platform page, which runs in the page.
  ["browser-context.ts", "await fetch(${targetJSON}"],
  // The single-instance lock on 127.0.0.1.
  ["single-instance.ts", "Bun.connect({"],
];

const CLIENT = /(^|[^\w.])(fetch|Bun\.fetch|Bun\.connect|new WebSocket|XMLHttpRequest|connect|createConnection|request)\(/;
const NODE_NET = /from\s+["'](node:)?(net|tls|http|https|http2|dgram)["']/;

test("the app's own connections all go through proxiedFetch", () => {
  const found: string[] = [];
  for (const file of readdirSync(DIR)) {
    if (!file.endsWith(".ts") || file.endsWith(".test.ts")) continue;
    const lines = readFileSync(join(DIR, file), "utf8").split(/\r?\n/);
    lines.forEach((line, i) => {
      const code = line.replace(/\/\/.*$/, "");
      if (NODE_NET.test(code)) found.push(`${file}:${i + 1}: ${line.trim()}`);
      // Methods (session.request, view.connect) are not matched: only bare calls.
      if (!CLIENT.test(code)) return;
      if (ALLOWED.some(([f, text]) => f === file && line.includes(text))) return;
      found.push(`${file}:${i + 1}: ${line.trim()}`);
    });
  }
  expect(found).toEqual([]);
});
