/** Serve generated messages and recorded ProtoJSON through Connect’s binary HTTP handlers. */
import {
  fromJson,
  isMessage,
  type MessageShape,
  toJson,
  type DescMethod,
  type DescMethodUnary,
  type DescMethodServerStreaming,
  type DescService,
  type JsonObject,
  type JsonValue,
  type Message,
} from "@bufbuild/protobuf";
import { Code, ConnectError, createConnectRouter, type HandlerContext } from "@connectrpc/connect";
import { createFetchHandler } from "@connectrpc/connect/protocol";
import { codeFromHttpStatus } from "@connectrpc/connect/protocol-connect";
import { PreconditionFailureSchema } from "../../../../google/rpc/error_details_pb";
import { AppService } from "../../app_service_pb";
import { ActionService } from "../../../action_service/api/contracts/action_service_pb";
import { OperatorActionService } from "../../../action_service/api/contracts/operator_action_service_pb";
import { WebPushService } from "../../../action_service/api/web_push/web_push_service_pb";
import { EgressAdmin } from "../../../egress/api/admin/egress_admin_pb";
import { EnvironmentService } from "../../../environments/v1/environment_service_pb";
import { HistoryService } from "../../../history_service/api/history/history_service_pb";
import { ConnectionService } from "../../../mcp_edge/api/connection/connection_service_pb";
import { PolicyService } from "../../../policy/v1/policy_service_pb";
import { SessionDispatcher } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { ThreadService } from "../../../thread_service/api/threads/threads_pb";

const services: DescService[] = [
  AppService,
  ActionService,
  OperatorActionService,
  WebPushService,
  EgressAdmin,
  EnvironmentService,
  HistoryService,
  ConnectionService,
  PolicyService,
  SessionDispatcher,
  ThreadService,
];
const methods = new Map<string, DescMethod>();
for (const service of services) {
  for (const method of service.methods) methods.set(service.typeName + "/" + method.name, method);
}
// These fixtures already speak Connect directly.
for (const method of [
  AppService.method.listThreadMetadata,
  AppService.method.watchThreadMetadata,
  SessionDispatcher.method.listSessionDispatches,
  EnvironmentService.method.listVolumes,
  EnvironmentService.method.createVolume,
  EnvironmentService.method.deleteVolume,
]) {
  methods.delete(method.parent.typeName + "/" + method.name);
}

function fixtureError(value: unknown, status: number): ConnectError {
  const body = value as {
    code?: number;
    message?: string;
    detail?: JsonValue;
    details?: JsonObject[];
    error?: { code?: number; message?: string };
  };
  const error = body?.error ?? body;
  const details = body?.details
    ?.filter((detail) => detail["@type"] === "type.googleapis.com/google.rpc.PreconditionFailure")
    .map((detail) => ({
      desc: PreconditionFailureSchema,
      value: fromJson(PreconditionFailureSchema, detail, { ignoreUnknownFields: true }),
    }));
  return new ConnectError(
    error?.message ??
      (typeof body?.detail === "string" ? body.detail : typeof value === "string" ? value : JSON.stringify(value)),
    error?.code ?? codeFromHttpStatus(status),
    undefined,
    details
  );
}

/** A controllable stream of ProtoJSON messages. Connect owns framing and terminal status. */
export class RpcStream extends Response {
  constructor(readonly frames: ReadableStream<unknown>) {
    super(null);
  }
}

/** Adapt fetch-shaped unit test stubs that inspect JSON request bodies and HTTP responses. */
export function connectFetch(fetcher: typeof fetch): typeof fetch {
  return async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), "http://test");
    const method = methods.get(url.pathname.split("/").slice(3).join("/"));
    // Fixture fetchers can delegate to another stub with an already decoded request.
    if (!method || typeof init?.body === "string") return fetcher(input, init);
    return rpcHandler(method, (message) => {
      return fetcher(url.pathname, {
        method: "POST",
        signal: init?.signal,
        headers: {
          "Content-Type": "application/json",
          Accept: method.methodKind === "server_streaming" ? "application/connect+json" : "application/json",
        },
        body: JSON.stringify(toJson(method.input, message)),
      });
    })(new Request(url, init));
  };
}

export interface RpcRoute {
  path: string;
  handle: (request: Request) => Promise<Response>;
}

/** Leave the RPC pending until the caller aborts it. */
export const UNANSWERED: unique symbol = Symbol("unanswered");

/** Visual fixtures receive generated requests and can return messages or recorded ProtoJSON. */
export function rpcRoute<M extends DescMethod>(
  backend: string,
  method: M,
  answer: (request: MessageShape<M["input"]>, signal: AbortSignal) => unknown
): RpcRoute {
  return {
    path: `/upstream/${backend}/${method.parent.typeName}/${method.name}`,
    handle: rpcHandler(method, (message, signal) => answer(message as MessageShape<M["input"]>, signal)),
  };
}

function rpcHandler(
  method: DescMethod,
  answer: (message: Message, signal: AbortSignal) => unknown
): RpcRoute["handle"] {
  const router = createConnectRouter({ grpc: false, grpcWeb: false });
  const respond = async (message: Message, context: HandlerContext) => {
    const response = await answer(message, context.signal);
    if (response === UNANSWERED) {
      return new Promise<never>((_, reject) => {
        context.signal.throwIfAborted();
        context.signal.addEventListener("abort", () => reject(context.signal.reason), { once: true });
      });
    }
    if (response === undefined) throw new ConnectError("No fixture for request", Code.NotFound);
    if (!(response instanceof Response) || response instanceof RpcStream) return response;
    if (!response.ok) {
      const text = await response.text();
      let value: unknown = text;
      try {
        value = JSON.parse(text);
      } catch {
        /* plain HTTP failure */
      }
      throw fixtureError(value, response.status);
    }
    const account = response.headers.get("Agentplane-Cache-Account");
    if (account) context.responseHeader.set("Agentplane-Cache-Account", account);
    const text = await response.text();
    return text ? (JSON.parse(text) as unknown) : {};
  };
  const decode = (value: unknown) =>
    isMessage(value, method.output)
      ? value
      : fromJson(method.output, value as JsonValue, { ignoreUnknownFields: true });
  if (method.methodKind === "unary") {
    router.rpc(method as DescMethodUnary, async (request: Message, context: HandlerContext) => {
      const response = await respond(request, context);
      return decode(response);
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
          yield decode(value);
        }
      } finally {
        await reader.cancel();
      }
    });
  } else throw new Error("Unsupported fixture " + method.name);
  const handle = createFetchHandler(router.handlers[0]!);
  return async (request) => {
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
