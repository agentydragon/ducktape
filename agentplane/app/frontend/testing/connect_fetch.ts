/** Serve generated messages through Connect's binary HTTP handlers. */
import {
  create,
  type MessageInitShape,
  type MessageShape,
  type DescMethod,
  type DescMethodUnary,
  type DescMethodServerStreaming,
  type Message,
} from "@bufbuild/protobuf";
import { Code, ConnectError, createConnectRouter, type HandlerContext } from "@connectrpc/connect";
import { createFetchHandler } from "@connectrpc/connect/protocol";

/** A controllable stream of response messages. Connect owns framing and terminal status. */
export class RpcStream<T> {
  constructor(readonly frames: ReadableStream<T>) {}
}

export interface RpcRoute {
  path: string;
  handle: (request: Request) => Promise<Response>;
}

/** Leave the RPC pending until the caller aborts it. */
export const UNANSWERED: unique symbol = Symbol("unanswered");

type Reply<M extends DescMethod> =
  | (M["methodKind"] extends "server_streaming"
      ? RpcStream<MessageInitShape<M["output"]>>
      : MessageInitShape<M["output"]>)
  | typeof UNANSWERED
  | undefined;

const RPC_BACKENDS: Readonly<Record<string, string>> = {
  "agentplane.action_service.ActionService": "actions",
  "agentplane.action_service.OperatorActionService": "actions",
  "agentplane.action_service.WebPushService": "actions",
  "agentplane.app.AppService": "app",
  "agentplane.egress.EgressAdmin": "egress",
  "agentplane.environments.v1.EnvironmentService": "environments",
  "agentplane.history_service.HistoryService": "history",
  "agentplane.mcp_edge.ConnectionService": "connections",
  "agentplane.policy.v1.PolicyService": "policy",
  "agentplane.runner_gateway.dispatcher.SessionDispatcher": "dispatcher",
  "agentplane.thread_service.api.threads.ThreadService": "threads",
};

function backendFor(method: DescMethod): string {
  const backend = RPC_BACKENDS[method.parent.typeName];
  if (backend === undefined) throw new Error(`No test backend for generated service ${method.parent.typeName}`);
  return backend;
}

/** The method determines both the request and the reply, including each watch frame. */
export function rpcRoute<M extends DescMethod>(
  method: M,
  answer: (request: MessageShape<M["input"]>, signal: AbortSignal) => Reply<M> | Promise<Reply<M>>
): RpcRoute {
  const router = createConnectRouter({ grpc: false, grpcWeb: false });
  const respond = async (message: Message, context: HandlerContext) => {
    const response = await answer(message as MessageShape<M["input"]>, context.signal);
    if (response === UNANSWERED) {
      return new Promise<never>((_, reject) => {
        context.signal.throwIfAborted();
        context.signal.addEventListener("abort", () => reject(context.signal.reason), { once: true });
      });
    }
    if (response === undefined) throw new ConnectError("No fixture for request", Code.NotFound);
    return response;
  };
  if (method.methodKind === "unary") {
    router.rpc(method as DescMethodUnary, async (request: Message, context: HandlerContext) => {
      const response = await respond(request, context);
      return create(method.output, response as Message);
    });
  } else if (method.methodKind === "server_streaming") {
    router.rpc(method as DescMethodServerStreaming, async function* (request: Message, context: HandlerContext) {
      const response = await respond(request, context);
      if (!(response instanceof RpcStream)) throw new Error("Expected RpcStream for " + method.name);
      const reader = response.frames.getReader();
      try {
        for (;;) {
          const { value, done } = await reader.read();
          if (done) return;
          yield create(method.output, value);
        }
      } finally {
        await reader.cancel();
      }
    });
  } else throw new Error("Unsupported fixture " + method.name);
  const handle = createFetchHandler(router.handlers[0]!);
  return {
    path: `/upstream/${backendFor(method)}/${method.parent.typeName}/${method.name}`,
    handle: async (request) => {
      const response = handle(request);
      if (method.methodKind === "unary") return response;
      // A watch can open and stay idle. The in-memory router normally defers
      // headers until its first message, so expose the open body independently.
      const stream = new TransformStream<Uint8Array, Uint8Array>();
      void response
        .then(
          (reply) => reply.body!.pipeTo(stream.writable),
          (reason: unknown) => stream.writable.abort(reason)
        )
        .catch(() => {
          /* Cancellation propagates through pipeTo. */
        });
      return new Response(stream.readable, { headers: { "Content-Type": "application/connect+proto" } });
    },
  };
}

/** Serve only the methods named by this test. Raw transport and non-RPC requests can use a fallback. */
export function rpcFetch(routes: readonly RpcRoute[], fallback?: typeof fetch): typeof fetch {
  return async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), "http://test");
    const route = routes.find(({ path }) => path === url.pathname);
    if (route) return route.handle(new Request(input instanceof Request ? input : url, init));
    if (fallback) return fallback(input, init);
    throw new Error(`Unexpected request to ${url.pathname}`);
  };
}
