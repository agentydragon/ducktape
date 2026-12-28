import { fixtureRequest, type RpcRoute } from "./connect_fetch";

export { rpcRoute, UNANSWERED } from "./connect_fetch";

/** Connect methods match exact paths. Ordinary HTTP routes may capture path parameters. */
export type Route =
  | RpcRoute
  | [
      method: string,
      pattern: RegExp,
      answer: (
        match: RegExpMatchArray,
        query: URLSearchParams,
        signal: AbortSignal | undefined,
        body: string | undefined
      ) => unknown,
    ];

const routes = new Map<string, Route>();

/** Fail at setup if a fixture would silently shadow an existing handler. */
export function registerRoutes(...entries: Route[]): void {
  for (const route of entries) {
    const key = Array.isArray(route) ? `${route[0]} ${route[1]}` : `POST ${route.path}`;
    if (routes.has(key)) throw new Error(`Duplicate fixture route: ${key}`);
    routes.set(key, route);
  }
}

export function clearRoutes(): void {
  routes.clear();
}

interface Ledger {
  pending: string[];
  violations: string[];
}

export const ledger: Ledger = { pending: [], violations: [] };
(window as unknown as { __visualNetworkLedger__: Ledger }).__visualNetworkLedger__ = ledger;

window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const { url, method, dispatch } = fixtureRequest(input, init);
  const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
  const key = `${method} ${url.pathname}${url.search}`;
  ledger.pending.push(key);
  let pending = true;
  const settle = () => {
    if (!pending) return;
    pending = false;
    ledger.pending.splice(ledger.pending.indexOf(key), 1);
  };
  const failed = (error: unknown) => {
    ledger.violations.push(`fixture failed for ${key}: ${String(error)}`);
  };
  try {
    for (const route of routes.values()) {
      if (!Array.isArray(route)) {
        const response = dispatch(route, { unanswered: settle, failed });
        if (response) return await response;
        continue;
      }
      const [routeMethod, pattern, answer] = route;
      const match = url.pathname.match(pattern);
      if (routeMethod !== method || !match) continue;
      const requestBody =
        typeof init?.body === "string" ? init.body : input instanceof Request ? await input.clone().text() : undefined;
      const body = await answer(match, url.searchParams, signal, requestBody);
      if (body instanceof Response) return body;
      if (body === undefined) return Response.json({ detail: `no such environment ${match[1]}` }, { status: 404 });
      return Response.json(body);
    }
    ledger.violations.push(`unmatched ${key}`);
    return Response.json({ detail: "not in the harness" }, { status: 503 });
  } catch (error) {
    if (!(signal?.aborted && signal.reason === error)) failed(error);
    throw error;
  } finally {
    settle();
  }
};
