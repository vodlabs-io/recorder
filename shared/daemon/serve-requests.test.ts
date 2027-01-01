import { describe, expect, test } from "bun:test";
import { serveRequests, type RequestMsg } from "./serve-requests";

// msg is a request message whose reply is recorded in replies.
function msg(n: number, replies: string[], reply = "inbox"): RequestMsg {
  return {
    json: <T>() => ({ n }) as T,
    reply,
    respond: (data: string) => {
      replies.push(data);
      return true;
    },
  };
}

async function* arrive(msgs: RequestMsg[]): AsyncIterable<RequestMsg> {
  for (const m of msgs) yield m;
}

const tick = () => new Promise((r) => setTimeout(r, 0));

describe("serveRequests", () => {
  test("by default handles one request at a time, in order", async () => {
    const replies: string[] = [];
    let running = 0;
    let most = 0;
    await serveRequests<{ n: number }, number>(
      "s",
      arrive([msg(1, replies), msg(2, replies), msg(3, replies)]),
      async ({ n }) => {
        running++;
        most = Math.max(most, running);
        await tick();
        running--;
        return n * 10;
      },
    );
    expect(most).toBe(1);
    expect(replies).toEqual(["10", "20", "30"]);
  });

  test("concurrent hands every request over as it arrives", async () => {
    const replies: string[] = [];
    const started: number[] = [];
    const release: (() => void)[] = [];
    await serveRequests<{ n: number }, number>(
      "s",
      arrive([msg(1, replies), msg(2, replies), msg(3, replies)]),
      ({ n }) => {
        started.push(n);
        return new Promise<number>((resolve) => release.push(() => resolve(n)));
      },
      { concurrent: true },
    );
    // All three are running before any has answered.
    expect(started).toEqual([1, 2, 3]);
    expect(replies).toEqual([]);
    release[2]();
    release[0]();
    release[1]();
    await tick();
    expect(replies).toEqual(["3", "1", "2"]);
  });

  test("a handler's throw is answered as an error, and the next request still served", async () => {
    const replies: string[] = [];
    const orig = console.error;
    console.error = () => {};
    try {
      for (const concurrent of [false, true]) {
        replies.length = 0;
        await serveRequests<{ n: number }, number>(
          "s",
          arrive([msg(1, replies), msg(2, replies)]),
          ({ n }) => {
            if (n === 1) throw new Error("boom");
            return n;
          },
          { concurrent },
        );
        await tick();
        expect(replies).toEqual(['{"error":"boom"}', "2"]);
      }
    } finally {
      console.error = orig;
    }
  });

  test("a request with no reply subject is handled but not answered", async () => {
    const replies: string[] = [];
    let handled = 0;
    await serveRequests("s", arrive([msg(1, replies, "")]), () => {
      handled++;
      return 1;
    });
    expect(handled).toBe(1);
    expect(replies).toEqual([]);
  });
});
