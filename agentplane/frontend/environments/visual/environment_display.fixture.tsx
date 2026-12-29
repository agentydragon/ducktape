import "@mantine/core/styles.css";
import { create } from "@bufbuild/protobuf";
import { PolicyService } from "../../../policy/api/policy_service_pb";
import { statusRoutes } from "../testing/environment_status_fixtures";
import { requiredEnvironment, addSuspendedEnvironments } from "../testing/environment_inventory";
import { registerRoutes, rpcRoute } from "../../testing/fetch_mock";
import { rpcWatch } from "../../testing/network";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";
import { HeadlampSchema } from "../../../app/public_config_pb";
import { EnvironmentStatusTrigger } from "../status_tooltip";
import { StatusView } from "../environment_status_view";
import { mount } from "../../testing/mount";
import { QueryClientProvider } from "@tanstack/react-query";
import { createAppQueryClient } from "../../transport/query";
import { EnvironmentIdentity } from "../../sessions/environment_identity";
import { ReferenceDirectoryProvider } from "../../references/directory";
import { liveStream } from "../../testing/stream_status";

import { streamRegistry } from "../../transport/stream_status";
import { Code, ConnectError } from "@connectrpc/connect";
import { identities } from "../../identities/testing/identities";

let unavailable: "identity" | "bindings" | undefined;
const caughtUp = { frame: { case: "caughtUp" as const, value: {} } };
registerRoutes(
  ...statusRoutes(),
  rpcRoute(PolicyService.method.watchIdentities, (_, signal) => {
    if (unavailable === "identity")
      throw new ConnectError("the Policy Service identity watch is unavailable", Code.Unavailable);
    return rpcWatch([...identities.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp], signal);
  }),
  rpcRoute(PolicyService.method.watchPolicySets, (_, signal) => rpcWatch([caughtUp], signal)),
  rpcRoute(PolicyService.method.watchPolicyBindings, (_, signal) => {
    if (unavailable === "bindings")
      throw new ConnectError("the Policy Service identity bindings watch is unavailable", Code.Unavailable);
    return rpcWatch([caughtUp], signal);
  })
);
// Match the routed content gutters and desktop sidebar.
const width = window.innerWidth - (window.innerWidth <= 560 ? 0 : 240) - 32;
export const display = {
  mountEnvironmentIdentity(identityName: string | null, outage?: typeof unavailable): void {
    unavailable = outage;
    if (outage) streamRegistry.now = () => Date.now() + 10000;
    const identityUid = identityName ? `identity-${identityName}` : null;
    mount(
      <HashRouter>
        <ReferenceDirectoryProvider>
          <Paper withBorder p="md" w={width} mx="auto">
            <EnvironmentIdentity
              identityName={identityName}
              identityUid={identityUid}
              environmentStream={liveStream("Environments")}
            />
          </Paper>
        </ReferenceDirectoryProvider>
      </HashRouter>
    );
  },
  mountEnvironmentStatusTrigger(name: string): void {
    const environment = requiredEnvironment(name);
    mount(
      <div style={{ display: "flex", justifyContent: "center", padding: 16 }}>
        <EnvironmentStatusTrigger environment={environment} />
      </div>
    );
  },
  mountEnvironmentStatus(name: string, preset?: string): void {
    if (name === "idle-suspended-environment") addSuspendedEnvironments();
    const environment = requiredEnvironment(name);
    if (preset) environment.configuration!.preset = preset;
    mount(
      <div style={{ width, marginInline: "auto" }}>
        <QueryClientProvider client={createAppQueryClient()}>
          <StatusView
            environment={environment}
            current
            headlamp={create(HeadlampSchema, {
              baseUrl: "https://headlamp.test.invalid",
              clusterName: "test-cluster",
            })}
            active
          />
        </QueryClientProvider>
      </div>
    );
  },
};
declare global {
  interface Window {
    display: typeof display;
  }
}
window.display = display;
