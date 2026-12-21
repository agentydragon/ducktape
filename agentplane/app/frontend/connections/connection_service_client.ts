/** Browser adapters for ConnectionService's generated Connect service. */
import { create } from "@bufbuild/protobuf";

import { binaryClient } from "../transport/connect";
import { required } from "../transport/response_fields";
import {
  ConnectionService,
  DecideConnectionEnrollmentRequestSchema,
  EnrollmentAllowSchema,
  GrantStatus,
  NewConnectionSchema,
  RebindConnectionRequestSchema,
  ReconnectConnectionSchema,
  UnbindConnectionRequestSchema,
  UpdateConnectionRequestSchema,
  type Connection,
  type WatchConnectionsResponse,
  type DecideConnectionEnrollmentResponse,
  type PreviewConnectionEnrollmentResponse,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import { Verdict } from "../../../action_service/api/contracts/action_service_pb";
import type { Identity } from "../../../proto/identity_pb";

const CONNECTIONS_PATH = "/upstream/connections";
const connections = binaryClient(ConnectionService, CONNECTIONS_PATH);
const MAX_INT64 = 9_223_372_036_854_775_807n;

export type ConsentPreview = {
  enrollment: PreviewConnectionEnrollmentResponse;
  identities: Identity[];
  connections: Connection[];
};

type ConsentConnectionChoice =
  | { kind: "new"; displayName: string }
  | { kind: "reconnect"; connectionId: string; expectedVersion: bigint; authorityChangeConfirmed: true };

export type ConsentDecision =
  | { verdict: "deny"; expectedVersion: bigint }
  | {
      verdict: "allow";
      expectedVersion: bigint;
      identity: Identity;
      connection: ConsentConnectionChoice;
    };

function expectedVersion(value: bigint): bigint {
  if (value < 1n) throw new Error("Connection version must be a positive integer");
  if (value > MAX_INT64) throw new Error("Connection version exceeds the protobuf int64 range");
  return value;
}

function validateConnection(connection: Connection): Connection {
  required(connection.createdAt, "Connection creation time");
  required(connection.updatedAt, "Connection update time");
  for (const grant of connection.grants) {
    required(grant.createdAt, "grant creation time");
    switch (grant.status) {
      case GrantStatus.PENDING:
      case GrantStatus.ACTIVE:
      case GrantStatus.REVOKED:
        break;
      case GrantStatus.UNSPECIFIED:
      default:
        throw new Error(`ConnectionService returned unknown grant status ${grant.status}`);
    }
  }
  return connection;
}

function validateConnections(connections: Connection[]): Connection[] {
  return connections.map(validateConnection);
}

function responseConnection(connection: Connection | undefined): Connection {
  return validateConnection(required(connection, "Connection"));
}

export function validateConnectionWatchFrame(frame: WatchConnectionsResponse): WatchConnectionsResponse {
  switch (frame.frame.case) {
    case "snapshot":
      frame.frame.value.connections.forEach(validateConnection);
      break;
    case "upsert":
      validateConnection(frame.frame.value);
      break;
    case undefined:
      throw new Error("ConnectionService watch sent an empty frame");
  }
  return frame;
}

export async function listConnections(): Promise<Connection[]> {
  const response = await connections.listConnections({});
  return validateConnections(response.connections);
}

export async function connectionIdentities(): Promise<Identity[]> {
  const response = await connections.listConnectionIdentities({});
  return response.identities;
}

export async function renameConnection(connection: Connection, displayName: string): Promise<Connection> {
  const request = create(UpdateConnectionRequestSchema, {
    connectionId: connection.id,
    expectedVersion: expectedVersion(connection.version),
    displayName,
  });
  const response = await connections.updateConnection(request);
  return responseConnection(response.connection);
}

export async function rebindConnection(connection: Connection, identity: Identity): Promise<Connection> {
  const request = create(RebindConnectionRequestSchema, {
    connectionId: connection.id,
    expectedVersion: expectedVersion(connection.version),
    identityUid: identity.uid,
  });
  const response = await connections.rebindConnection(request);
  return responseConnection(response.connection);
}

export async function unbindConnection(connection: Connection): Promise<Connection> {
  const request = create(UnbindConnectionRequestSchema, {
    connectionId: connection.id,
    expectedVersion: expectedVersion(connection.version),
  });
  const response = await connections.unbindConnection(request);
  return responseConnection(response.connection);
}

export async function previewConsent(handle: string): Promise<ConsentPreview> {
  const [enrollment, identities, connectionRows] = await Promise.all([
    connections.previewConnectionEnrollment({ handle }),
    connections.listConnectionIdentities({}),
    connections.listConnections({}),
  ]);
  required(enrollment.expiresAt, "enrollment expiry");
  return {
    enrollment,
    identities: identities.identities,
    connections: validateConnections(connectionRows.connections),
  };
}

export async function decideConsent(
  handle: string,
  decision: ConsentDecision
): Promise<DecideConnectionEnrollmentResponse> {
  const request =
    decision.verdict === "deny"
      ? create(DecideConnectionEnrollmentRequestSchema, {
          handle,
          expectedVersion: expectedVersion(decision.expectedVersion),
          decision: { case: "deny", value: {} },
        })
      : create(DecideConnectionEnrollmentRequestSchema, {
          handle,
          expectedVersion: expectedVersion(decision.expectedVersion),
          decision: {
            case: "allow",
            value: create(EnrollmentAllowSchema, {
              identityUid: decision.identity.uid,
              connection:
                decision.connection.kind === "new"
                  ? {
                      case: "newConnection",
                      value: create(NewConnectionSchema, { displayName: decision.connection.displayName }),
                    }
                  : {
                      case: "reconnect",
                      value: create(ReconnectConnectionSchema, {
                        connectionId: decision.connection.connectionId,
                        expectedVersion: expectedVersion(decision.connection.expectedVersion),
                        authorityChangeConfirmed: decision.connection.authorityChangeConfirmed,
                      }),
                    },
            }),
          },
        });
  const response = await connections.decideConnectionEnrollment(request);
  switch (response.verdict) {
    case Verdict.ALLOW:
    case Verdict.DENY:
      break;
    case Verdict.UNSPECIFIED:
    default:
      throw new Error(`ConnectionService returned unknown consent verdict ${response.verdict}`);
  }
  return response;
}
