import { create } from "@bufbuild/protobuf";
import { timestampFromDate, timestampFromMs } from "@bufbuild/protobuf/wkt";

import { Verdict } from "../../../action_service/api/contracts/action_service_pb";
import { EgressAdmin, WatchCredentialsResponseSchema } from "../../../egress/api/admin/egress_admin_pb";
import {
  ConnectionService,
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import { IdentitySchema as PrincipalIdentitySchema, ServiceAccountSchema } from "../../../proto/identity_pb";
import { PERSONAL_IDENTITY_UID, sampleConnection } from "../connections/testing/fixture";
import { NOW } from "./clock";
import { rpcRoute, type RpcRoute } from "./connect_fetch";
import { liveRpcWatch, rpcWatch } from "./network";

const snapshotComplete = { frame: { case: "snapshotComplete", value: {} } } as const;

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
          identity: undefined,
          caller: create(ServiceAccountSchema, { namespace: "agentplane-visual", name: "retired" }),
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
        {
          frame: {
            case: "snapshot" as const,
            value: { connections: [sampleConnection(), ...retiredConnectionRows()] },
          },
        },
        snapshotComplete,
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
  rpcRoute(EgressAdmin.method.watchCredentials, (_input, signal) =>
    rpcWatch(
      [
        create(WatchCredentialsResponseSchema, {
          frame: {
            case: "snapshot",
            value: {
              credentials: [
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
              ],
            },
          },
        }),
        create(WatchCredentialsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }),
      ],
      signal
    )
  ),
];
