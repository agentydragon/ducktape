import { MantineProvider } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, createElement, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, vi } from "vitest";
import { toJson, type DescMethod, type JsonValue } from "@bufbuild/protobuf";
import { rpcFetch, rpcRoute, type RpcRoute } from "../../testing/connect_fetch";
import { createAppQueryClient } from "../../transport/query";

const mounted: Array<{ root: ReturnType<typeof createRoot>; container: HTMLDivElement }> = [];

export interface Sent {
  path: string;
  body: JsonValue;
}

/** Mounts the ConnectionService UI without installing the Action-only fetch mock. */
export async function mountConnectionService(node: ReactNode): Promise<HTMLDivElement> {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  mounted.push({ root, container });
  await act(async () =>
    root.render(
      createElement(
        QueryClientProvider,
        { client: createAppQueryClient() },
        createElement(MantineProvider, { env: "test" }, node)
      )
    )
  );
  return container;
}

type Register = <M extends DescMethod>(method: M, answer: Parameters<typeof rpcRoute<M>>[1]) => RpcRoute;

/** Record requests as ProtoJSON for the assertions. Handlers receive the generated messages. */
export function answerConnectionRPCs(routes: (on: Register) => RpcRoute[]): Sent[] {
  const sent: Sent[] = [];
  const on: Register = (method, answer) => {
    const route: RpcRoute = rpcRoute(method, (request, signal) => {
      sent.push({ path: route.path, body: toJson(method.input, request) });
      return answer(request, signal);
    });
    return route;
  };
  vi.stubGlobal("fetch", rpcFetch(routes(on)));
  return sent;
}

afterEach(async () => {
  for (const item of mounted.splice(0)) {
    await act(async () => item.root.unmount());
    item.container.remove();
  }
  vi.unstubAllGlobals();
});
