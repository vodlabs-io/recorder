// serveRequests answers the request-reply messages of one subscription: it
// JSON-decodes each request, awaits the handler, and replies with the handler's
// JSON result (or an { error } object on throw). Kept apart from session.ts,
// with only the slice of a NATS message it uses, so it can be tested without a
// connection.
//
// By default requests are handled one at a time, in order. With concurrent, each
// request is handed to the handler as it arrives: a handler that bounds its own
// wait (browser-context's acquire()) then answers every request inside the
// requester's timeout, instead of working, one by one, through a queue of
// requests their senders have already given up on.
//
// This module must stay runtime-agnostic: no Bun, node, electrobun, or DOM
// APIs.

export type RequestMsg = {
  json<T>(): T;
  reply?: string;
  respond(data: string): boolean | void;
};

export type ServeOptions = {
  concurrent?: boolean;
};

export async function serveRequests<Req, Res>(
  subject: string,
  sub: AsyncIterable<RequestMsg>,
  handler: (req: Req) => Promise<Res> | Res,
  opts: ServeOptions = {},
): Promise<void> {
  const serve = async (m: RequestMsg): Promise<void> => {
    let reply: unknown;
    try {
      reply = await handler(m.json<Req>());
    } catch (err) {
      console.error(`request handler (${subject}) failed:`, err);
      reply = { error: err instanceof Error ? err.message : String(err) };
    }
    if (m.reply) {
      try {
        m.respond(JSON.stringify(reply));
      } catch (err) {
        console.error(`request reply (${subject}) failed:`, err);
      }
    }
  };
  for await (const m of sub) {
    if (opts.concurrent) void serve(m);
    else await serve(m);
  }
}
