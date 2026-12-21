import { fromJson, type DescMethod, type MessageShape } from "@bufbuild/protobuf";
import { connectFetch } from "./connect_fetch";
/** Browser fetch stub and request ledger shared by the visual harnesses. */

/** An answer is a JSON body, `undefined` for 404, a ready `Response` for any other status, or
 * `UNANSWERED`. */
export type Route = [
  method: string,
  pattern: RegExp,
  answer: (
    match: RegExpMatchArray,
    query: URLSearchParams,
    signal: AbortSignal | undefined,
    body: string | undefined,
    binaryBody: Uint8Array | undefined
  ) => unknown,
];

export function rpcRoute<M extends DescMethod>(
  backend: string,
  method: M,
  answer: (request: MessageShape<M["input"]>, signal: AbortSignal | undefined) => unknown
): Route {
  const service = method.parent.typeName.replaceAll(".", "\\.");
  return [
    "POST",
    new RegExp(`^/upstream/${backend}/${service}/${method.name}$`),
    (_match, _query, signal, body) => {
      if (body === undefined) throw new Error(`Missing ${method.name} request`);
      return answer(fromJson<M["input"]>(method.input, JSON.parse(body)), signal);
    },
  ];
}

export const routes: Route[] = [];

/**
 * An answer that never comes, as for a request queued behind the browser's connection limit: the
 * fetch stays pending until its signal aborts, and the ledger does not wait for it.
 */
export const UNANSWERED: unique symbol = Symbol("unanswered");

interface Ledger {
  pending: string[];
  violations: string[];
}

const ledger: Ledger = { pending: [], violations: [] };
(window as unknown as { __visualNetworkLedger__: Ledger }).__visualNetworkLedger__ = ledger;

function bodyBytes(body: BodyInit | null | undefined): Uint8Array | undefined {
  if (body instanceof Uint8Array) return new Uint8Array(body);
  if (body instanceof ArrayBuffer) return new Uint8Array(body);
  return undefined;
}

window.fetch = connectFetch(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const url = new URL(
    typeof input === "string" ? input : input instanceof Request ? input.url : input.href,
    "http://harness"
  );
  const method = (init?.method ?? (input instanceof Request ? input.method : "GET")).toUpperCase();
  const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
  const key = `${method} ${url.pathname}${url.search}`;
  ledger.pending.push(key);
  try {
    for (const [routeMethod, pattern, answer] of routes) {
      const match = url.pathname.match(pattern);
      if (routeMethod !== method || !match) continue;
      let requestBody = typeof init?.body === "string" ? init.body : undefined;
      let binaryBody = bodyBytes(init?.body);
      if (init?.body == null && input instanceof Request && input.body !== null) {
        const request = input.clone();
        const contentType = new Headers(init?.headers ?? request.headers).get("content-type") ?? "";
        if (contentType.includes("proto")) binaryBody = new Uint8Array(await request.arrayBuffer());
        else requestBody = await request.text();
      }
      const body = answer(match, url.searchParams, signal, requestBody, binaryBody);
      if (body === UNANSWERED) {
        return new Promise<Response>((_resolve, reject) => {
          if (signal) signal.addEventListener("abort", () => reject(signal.reason), { once: true });
        });
      }
      if (body instanceof Response) return body;
      if (body === undefined) return Response.json({ detail: `no such sandbox ${match[1]}` }, { status: 404 });
      return Response.json(body);
    }
    ledger.violations.push(`unmatched ${key}`);
    return Response.json({ detail: "not in the harness" }, { status: 503 });
  } finally {
    ledger.pending.splice(ledger.pending.indexOf(key), 1);
  }
});
