/** Adapt recorded HTTP fixtures to the binary Connect client.
 * Only test data uses the historical App paths. Upstream services still supply HTTP annotations. */
import {
  fromBinary,
  fromJson,
  getOption,
  toBinary,
  toJson,
  type DescMethod,
  type DescService,
  type JsonObject,
  type JsonValue,
} from "@bufbuild/protobuf";
import { ConnectError } from "@connectrpc/connect";
import { createEnvelopeReadableStream, encodeEnvelope } from "@connectrpc/connect/protocol";
import {
  codeFromHttpStatus,
  createEndStreamSerialization,
  endStreamFlag,
  errorToJson,
} from "@connectrpc/connect/protocol-connect";
import { PreconditionFailureSchema } from "../../../../google/rpc/error_details_pb";
import { http } from "../../../../google/api/annotations_pb";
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

// These keys address recorded fixtures, never the App server.
const appFixtures = new Map<DescMethod, { verb: string; path: string }>([
  [AppService.method.listModels, { verb: "get", path: "/v1/models" }],
  [AppService.method.listSandboxPresets, { verb: "get", path: "/v1/presets" }],
  [AppService.method.getSystemStatus, { verb: "get", path: "/v1/system/status" }],
  [AppService.method.getJournalStats, { verb: "get", path: "/v1/system/journal-stats" }],
  [AppService.method.getFrontendConfig, { verb: "get", path: "/v1/frontend-config" }],
  [AppService.method.getSandboxForm, { verb: "get", path: "/v1/sandbox-form" }],
  [AppService.method.getThreadMetadata, { verb: "get", path: "/v1/threads/{thread_id}" }],
  [AppService.method.renameThread, { verb: "patch", path: "/v1/threads/{thread_id}" }],
  [
    AppService.method.acknowledgeCommandNotice,
    { verb: "post", path: "/v1/threads/{thread_id}/notice-acknowledgements" },
  ],
  [
    AppService.method.batchGetCommandNoticeAcknowledgements,
    { verb: "post", path: "/v1/threads/{thread_id}/notice-acknowledgements:batchGet" },
  ],
  [
    AppService.method.listCommandNoticeAcknowledgements,
    { verb: "get", path: "/v1/threads/{thread_id}/notice-acknowledgements" },
  ],
  [AppService.method.listDraftThreads, { verb: "get", path: "/v1/draft-threads" }],
  [AppService.method.listThreadDrafts, { verb: "get", path: "/v1/threads/{thread_id}/drafts" }],
  [AppService.method.writeThreadDraft, { verb: "post", path: "/v1/threads/{thread_id}/drafts" }],
  [AppService.method.createSession, { verb: "post", path: "/environment-uids/{sandbox_uid}/sessions" }],
]);

function queryFields(query: URLSearchParams, value: JsonValue, name: string): void {
  if (Array.isArray(value)) {
    for (const item of value) queryFields(query, item, name);
  } else if (value !== null && typeof value === "object") {
    for (const [field, item] of Object.entries(value)) queryFields(query, item, name + "." + field);
  } else query.append(name, String(value));
}

function fixtureRequest(
  method: DescMethod,
  prefix: string,
  data: Uint8Array,
  signal: AbortSignal | null | undefined
): [string, RequestInit] {
  const message = fromBinary(method.input, data);
  const useProtoFieldName = method === AppService.method.createSession;
  const json = toJson(method.input, message, { useProtoFieldName }) as JsonObject;
  const binding = getOption(method, http);
  const rule =
    binding.additionalBindings.find(
      (b) =>
        typeof b.pattern.value === "string" &&
        b.pattern.value.includes("identity-uids") &&
        (json.uid || json.identityUid)
    ) ?? binding;
  const fixture = appFixtures.get(method);
  const verb = fixture?.verb ?? rule.pattern.case;
  const template = fixture?.path ?? rule.pattern.value;
  if (!verb || typeof template !== "string") throw new Error("Missing fixture for " + method.name);
  const path = template.replace(/\{(\w+)\}/g, (_, field: string) => {
    const key = useProtoFieldName ? field : method.input.fields.find((f) => f.name === field)!.jsonName;
    const id = String(json[key] ?? "");
    delete json[key];
    return encodeURIComponent(id);
  });
  if (method === AppService.method.createSession) prefix = "";
  if (
    method === AppService.method.listModels ||
    method === AppService.method.listSandboxPresets ||
    method === AppService.method.getFrontendConfig ||
    method === AppService.method.getSandboxForm
  )
    prefix = "/upstream/app-config";
  const init: RequestInit = {
    method: verb.toUpperCase(),
    signal,
    headers: { Accept: method.methodKind === "server_streaming" ? "application/x-ndjson" : "application/json" },
  };
  if (fixture ? verb !== "get" : rule.body === "*") {
    init.body = JSON.stringify(json);
    init.headers = { "Content-Type": "application/json" };
    return [prefix + path, init];
  }
  const query = new URLSearchParams();
  const snake =
    method.parent === HistoryService ||
    method.name === "WatchSubscriptions" ||
    method.name === "ListSubscriptions" ||
    method.name === "WatchMailbox" ||
    method.name === "WatchSessions" ||
    method.name === "WatchHistoricalThreads" ||
    method.name === "ListRuntimeAssignments" ||
    method.parent === ThreadService;
  const values = snake ? (toJson(method.input, message, { useProtoFieldName: true }) as JsonObject) : json;
  for (const field of method.input.fields) {
    const key = snake ? field.name : field.jsonName;
    if (field.jsonName in json) queryFields(query, values[key], key);
  }
  if (method.name === "WatchSessionSummaries") {
    const request = fromBinary(HistoryService.method.watchSessionSummaries.input, data);
    const paths = request.selected?.fieldMask?.paths;
    if (paths) query.set("selected.field_mask", paths.join(","));
  }
  if (["WatchSessions", "WatchHistoricalThreads"].includes(method.name) && !query.has("resume_token"))
    query.set("resume_token", "");
  if (["WatchSubscriptions", "ListSubscriptions"].includes(method.name) && !query.has("after_version"))
    query.set("after_version", "0");
  if (method.name === "WatchMailbox" && !query.has("after_cursor")) query.set("after_cursor", "0");
  if (method.name === "ListActionRequestHistory" && !query.has("includeAutoAllowed"))
    query.set("includeAutoAllowed", "false");
  return [prefix + path + (query.size ? "?" + query.toString() : ""), init];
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

const streamHeaders = { "Content-Type": "application/connect+proto" };
function finish(error?: ConnectError): Uint8Array {
  const end = createEndStreamSerialization({});
  return encodeEnvelope(endStreamFlag, end.serialize({ metadata: new Headers(), error }));
}

function watchResponse(method: DescMethod, body: ReadableStream<Uint8Array<ArrayBuffer>>): Response {
  let partial = "";
  const stream = body.pipeThrough(new TextDecoderStream()).pipeThrough(
    new TransformStream<string, Uint8Array>({
      transform(chunk, controller) {
        const lines = (partial + chunk).split("\n");
        partial = lines.pop() ?? "";
        for (const line of lines) {
          if (!line) continue;
          const frame = JSON.parse(line) as { result: JsonValue; error?: unknown };
          if (frame.error) {
            controller.enqueue(finish(fixtureError(frame.error, 500)));
            controller.terminate();
            return;
          }
          controller.enqueue(
            encodeEnvelope(
              0,
              toBinary(method.output, fromJson(method.output, frame.result, { ignoreUnknownFields: true }))
            )
          );
        }
      },
      flush(controller) {
        controller.enqueue(finish());
      },
    })
  );
  return new Response(stream, { headers: streamHeaders });
}

export function connectFetch(fetcher: typeof fetch): typeof fetch {
  return async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), "http://test");
    const match = /^(\/upstream\/[^/]+)\/(.+)$/.exec(url.pathname);
    const method = match && methods.get(match[2]);
    if (!method || !match) return fetcher(input, init);
    const request = new Request(url, init);
    const streaming = method.methodKind === "server_streaming";
    const bytes = streaming
      ? (await createEnvelopeReadableStream(request.body!).getReader().read()).value!.data
      : new Uint8Array(await request.arrayBuffer());
    const response = await fetcher(...fixtureRequest(method, match[1], bytes, init?.signal));
    if (!response.ok) {
      const text = await response.text();
      let value: unknown = text;
      try {
        value = JSON.parse(text);
      } catch {
        /* plain HTTP failure */
      }
      const error = fixtureError(value, response.status);
      // A Connect stream reports even an immediate RPC refusal in the end-stream envelope.
      if (streaming) return new Response(new Uint8Array(finish(error)), { headers: streamHeaders });
      return Response.json(errorToJson(error, {}), { status: response.status });
    }
    if (streaming) return watchResponse(method, response.body!);
    const text = await response.text();
    const value: JsonValue = text ? JSON.parse(text) : {};
    const key = method === AppService.method.createSession ? "session" : getOption(method, http).responseBody;
    const message = fromJson(method.output, key ? { [key]: value } : value, { ignoreUnknownFields: true });
    const headers = new Headers(response.headers);
    headers.set("content-type", "application/proto");
    return new Response(new Uint8Array(toBinary(method.output, message)), { headers });
  };
}
