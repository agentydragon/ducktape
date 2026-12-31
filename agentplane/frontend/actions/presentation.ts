import { toJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";

import {
  ExecutionErrorSchema,
  McpLifecycle,
  McpUnavailableReason,
  type ActionIdentity,
  type ActionRequest,
  type Execution,
} from "../../action_service/api/action_service_pb";
import { ExecutionProfileMode } from "../../action_service/api/execution_profile_mode_pb";

/** The tool renderers and notification text consume the argument JSON the caller submitted. */
export function actionArguments(request: ActionRequest): JsonObject {
  return request.arguments ?? {};
}

/** MCP executions keep the complete CallToolResult in their protobuf Value. */
export function executionResult(execution: Execution | undefined): JsonValue | undefined {
  return execution?.result === undefined ? undefined : toJson(ValueSchema, execution.result);
}

/** The typed error as its ProtoJSON, which the history view shows as is. */
export function executionError(execution: Execution | undefined): JsonValue | undefined {
  return execution?.error === undefined ? undefined : toJson(ExecutionErrorSchema, execution.error);
}

export type ActionProfile = ActionRequest["executionProfile"];

export function supportsSessionReadProfile(profile: ActionProfile): boolean {
  return (
    !profile ||
    profile.mode === ExecutionProfileMode.CALLER_IDENTITY ||
    profile.mode === ExecutionProfileMode.ACTION_SERVICE
  );
}

export type PresentedAction = ActionIdentity & { presentationContract?: string; rpcMethod?: string };

export function actionIdentity(request: ActionRequest): PresentedAction {
  if (request.action === undefined) throw new Error("The Action Service omitted ActionRequest.action.");
  return { ...request.action, presentationContract: request.presentationContract, rpcMethod: request.rpcMethod };
}

/** The registry keys a reflected RPC by its recorded service path and method name, any other Action by its group. */
export function presentationGroup(action: PresentedAction): string | undefined {
  if (!action.rpcMethod) return action.group;
  const [, service, method] = /^\/([^/]+)\/([^/]+)$/.exec(action.rpcMethod) ?? [];
  return service && method === action.name ? `/${service}` : undefined;
}

/** The contract: prefix contains a colon, which an ActionGroup key cannot contain. */
export function actionPresentation<T>(
  registry: ReadonlyMap<string, ReadonlyMap<string, T>>,
  action: PresentedAction
): T | undefined {
  const contract = action.presentationContract;
  if (!contract) {
    const group = presentationGroup(action);
    return group === undefined ? undefined : registry.get(group)?.get(action.name);
  }
  const match = /^([a-z][a-z0-9_]*)\.([a-z][a-z0-9_]*)$/.exec(contract);
  const [, family, operation] = match ?? [];
  if (!family || !operation) return undefined;
  return registry.get(`contract:${family}`)?.get(operation);
}

/** Newer caller kinds may be unknown to this UI, so the wire contract can omit both known forms. */
export type ActionCaller =
  | { kind: "service-account"; account: NonNullable<ActionRequest["caller"]>; uid?: string }
  | { kind: "identity"; identity: NonNullable<ActionRequest["callerIdentity"]> }
  | { kind: "unknown" };

export function actionCaller(request: ActionRequest): ActionCaller {
  if (request.caller !== undefined && request.callerIdentity !== undefined) {
    throw new Error("The Action Service returned multiple ActionRequest callers.");
  }
  if (request.caller !== undefined) {
    return {
      kind: "service-account",
      account: request.caller,
      ...(request.callerUid === undefined ? {} : { uid: request.callerUid }),
    };
  }
  if (request.callerIdentity !== undefined) return { kind: "identity", identity: request.callerIdentity };
  return { kind: "unknown" };
}

/** The execution principal identified by a recorded profile or a reflected native RPC receipt. */
export function executionPrincipal(request: ActionRequest):
  | {
      label: string;
      canApprove: boolean;
      unavailableReason?: string;
      operatorIdentityUid?: string;
      callingIdentity?: NonNullable<ActionRequest["callerIdentity"]>;
    }
  | undefined {
  const profile = request.executionProfile;
  if (profile === undefined) {
    // Only reflected native Actions record an RPC method. Their unprofiled executor delegates
    // to the recorded caller Identity. For other executors the requester need not run the Action.
    return request.rpcMethod && !request.runAsIdentityUid && request.callerIdentity?.uid
      ? callingIdentityPrincipal(request.callerIdentity)
      : undefined;
  }

  switch (profile.mode) {
    case ExecutionProfileMode.CALLER_IDENTITY: {
      if (request.runAsIdentityUid) {
        return {
          label: `Operator Identity · UID ${request.runAsIdentityUid}`,
          operatorIdentityUid: request.runAsIdentityUid,
          canApprove: true,
        };
      }
      const caller = actionCaller(request);
      if (caller.kind === "identity") return callingIdentityPrincipal(caller.identity);
      return {
        label: "Calling Identity (not recorded on this request)",
        canApprove: false,
        unavailableReason: "The request does not identify the caller Identity selected by this profile.",
      };
    }
    case ExecutionProfileMode.ACTION_SERVICE:
      return { label: "Agentplane Action Service workload", canApprove: true };
    default:
      return {
        label: "Unknown execution principal",
        canApprove: false,
        unavailableReason: "The selected profile does not identify an execution principal this app can verify.",
      };
  }
}

function callingIdentityPrincipal(identity: NonNullable<ActionRequest["callerIdentity"]>) {
  return {
    label: `Calling Identity ${identity.name} · UID ${identity.uid}`,
    callingIdentity: identity,
    canApprove: true,
  };
}

export function mcpLifecycleLabel(value: McpLifecycle): string {
  switch (value) {
    case McpLifecycle.DISCONNECTED:
      return "disconnected";
    case McpLifecycle.CONNECTING:
      return "connecting";
    case McpLifecycle.DISCOVERING:
      return "discovering";
    case McpLifecycle.AVAILABLE:
      return "available";
    case McpLifecycle.DRAINING:
      return "draining";
    case McpLifecycle.STOPPED:
      return "stopped";
    default:
      return `unknown (${value})`;
  }
}

export function mcpUnavailableReasonLabel(value: McpUnavailableReason | undefined): string | null {
  switch (value) {
    case undefined:
    case McpUnavailableReason.UNSPECIFIED:
      return null;
    case McpUnavailableReason.CONNECT_FAILED:
      return "connect_failed";
    case McpUnavailableReason.DISCOVERY_FAILED:
      return "discovery_failed";
    case McpUnavailableReason.INVALID_CATALOG:
      return "invalid_catalog";
    case McpUnavailableReason.LINKAGE_UNAVAILABLE:
      return "linkage_unavailable";
    case McpUnavailableReason.SESSION_FAILED:
      return "session_failed";
    case McpUnavailableReason.SUPERVISOR_STOPPED:
      return "supervisor_stopped";
    default:
      return `unknown (${value})`;
  }
}
