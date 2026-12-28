import { create } from "@bufbuild/protobuf";
import { timestampFromDate, timestampFromMs } from "@bufbuild/protobuf/wkt";

import { Verdict } from "../../../action_service/api/action_service_pb";
import { EgressAdminService, WatchCredentialsResponseSchema } from "../../../egress/api/egress_admin_pb";
import {
  ConnectionService,
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection_service_pb";
import { IdentitySchema as PrincipalIdentitySchema } from "../../../proto/identity_pb";
import { PERSONAL_IDENTITY_UID, sampleConnection } from "./fixture";
import { NOW } from "../../testing/clock";
import { rpcRoute, type RpcRoute } from "../../testing/connect_fetch";
import { liveRpcWatch, rpcWatch } from "../../testing/network";

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

function retiredConnectionRows(): Connection[] {
  const sample = sampleConnection();
  return [
    create(ConnectionSchema, {
      ...sample,
      id: "10000000-0000-4000-8000-000000000002",
      displayName: "Retired research client",
      boundIdentity: undefined,
      grants: sample.grants.map((grant) =>
        create(GrantSchema, {
          ...grant,
          id: "20000000-0000-4000-8000-000000000002",
          connectionId: "10000000-0000-4000-8000-000000000002",
          identity: create(PrincipalIdentitySchema, { name: "retired", uid: "30000000-0000-4000-8000-000000000004" }),
          status: GrantStatus.REVOKED,
          revokedAt: timestampFromDate(new Date("2026-09-09T12:03:00Z")),
        })
      ),
    }),
  ];
}

export const connectionRoutes: RpcRoute[] = [
  rpcRoute(ConnectionService.method.listConnections, () => ({
    connections: [sampleConnection(), ...retiredConnectionRows()],
  })),
  rpcRoute(ConnectionService.method.listConnectionIdentities, () =>
    create(ListConnectionIdentitiesResponseSchema, {
      identities: [
        create(PrincipalIdentitySchema, { name: "personal", uid: PERSONAL_IDENTITY_UID }),
        create(PrincipalIdentitySchema, {
          name: "operator-assistant",
          uid: "30000000-0000-4000-8000-000000000003",
        }),
      ],
    })
  ),
  rpcRoute(ConnectionService.method.previewConnectionEnrollment, () => ({
    clientId: "test-client-registration-5d46c4f2",
    clientName: "Test external client",
    redirectUri: "https://test-client.example/oauth/callback",
    expiresAt: timestampFromMs(NOW + 10 * 60_000),
    version: 1n,
  })),
  rpcRoute(ConnectionService.method.watchConnections, (_input, signal) =>
    liveRpcWatch(
      ConnectionService.method.watchConnections,
      [
        ...[sampleConnection(), ...retiredConnectionRows()].map((value) => ({
          frame: { case: "upsert" as const, value },
        })),
        caughtUp,
      ],
      () => [
        {
          frame: {
            case: "upsert" as const,
            value: create(ConnectionSchema, { ...sampleConnection(), displayName: "Updated OAuth client" }),
          },
        },
      ],
      signal
    )
  ),
  rpcRoute(ConnectionService.method.decideConnectionEnrollment, () => ({
    verdict: Verdict.ALLOW,
    redirectUrl: "https://idp.test/held-authorization",
  })),
];

export const credentialRoutes: RpcRoute[] = [
  rpcRoute(EgressAdminService.method.watchCredentials, (_input, signal) =>
    rpcWatch(
      [
        ...[
          {
            name: "harness-github-pat",
            uid: "credential-uid",
            description: "GitHub API access",
            targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
          },
          {
            name: "harness-kube-token",
            uid: "credential-kube-uid",
            description: "Kubernetes API access as kube-reader",
            targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
            kubernetesServiceAccount: { namespace: "agentplane-visual", name: "kube-reader" },
          },
          {
            name: "build-cache",
            uid: "credential-build-cache",
            description: "Build cache access",
            targets: [{ method: 2, header: "x-build-cache-key" }],
          },
        ].map((value) => create(WatchCredentialsResponseSchema, { frame: { case: "upsert", value } })),
        create(WatchCredentialsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
      ],
      signal
    )
  ),
];
