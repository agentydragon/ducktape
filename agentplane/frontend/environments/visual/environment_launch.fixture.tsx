import "@mantine/core/styles.css";

import { Button, Group, Paper, SegmentedControl, Stack, Text, TextInput, Title } from "@mantine/core";
import { Routes } from "react-router";

import { environmentScreenRoutes, environmentScreens } from "../../environments/testing/environment_screens";
import { registerRoutes } from "../../testing/fetch_mock";
import { LiveProviders } from "../../testing/live_page";
import { mountPage } from "../../testing/page_frame";
import { modelFlags } from "../../sessions/testing/model_routes";
import { IDLE_SESSION } from "../../sessions/testing/session_ids";
import { addSuspendedEnvironments } from "../testing/environment_inventory";

registerRoutes(...environmentScreenRoutes);

function mountRoute(route: string): void {
  mountPage(
    route,
    <LiveProviders>
      <Routes>{environmentScreens}</Routes>
    </LiveProviders>
  );
}

// Static review mockup. This does not use the Session writer or change the App launch flow.
function mountLaunchProposal(): void {
  mountPage(
    "/environments/ready-environment",
    <Paper withBorder p="md" radius="md" role="group" aria-label="Proposed new session">
      <Stack gap="sm">
        <Title order={5}>New session · ready-environment</Title>
        <Stack gap={4}>
          <Text size="sm" fw={500}>
            Working directory
          </Text>
          <SegmentedControl
            fullWidth
            aria-label="Working directory"
            value="existing"
            data={[
              { label: "New folder", value: "new" },
              { label: "Existing path", value: "existing" },
            ]}
            readOnly
          />
          <TextInput aria-label="Existing path" value="/state/workspaces/example-repo" readOnly />
        </Stack>
        <Stack gap={4}>
          <Text size="sm">Claude · Harness Claude Model</Text>
          <Text size="sm" c="dimmed">
            Execution identity: environment-policy-identity
          </Text>
        </Stack>
        <Group justify="space-between">
          <Button variant="subtle">Customize</Button>
          <Button>Create session</Button>
        </Group>
      </Stack>
    </Paper>
  );
}

declare global {
  interface Window {
    launch: {
      mountRoute: typeof mountRoute;
      mountLaunchProposal: typeof mountLaunchProposal;
      addSuspendedEnvironments: typeof addSuspendedEnvironments;
      IDLE_SESSION: typeof IDLE_SESSION;
      modelFlags: typeof modelFlags;
    };
  }
}
window.launch = { mountRoute, mountLaunchProposal, addSuspendedEnvironments, IDLE_SESSION, modelFlags };
