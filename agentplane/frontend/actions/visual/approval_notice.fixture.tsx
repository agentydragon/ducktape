import "@mantine/core/styles.css";

import { Button, Group, Paper, Stack, Text } from "@mantine/core";
import { create } from "@bufbuild/protobuf";
import { ExecutionProfileSchema } from "../../../action_service/api/action_service_pb";
import { ExecutionProfileMode } from "../../../action_service/api/execution_profile_mode_pb";
import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { mount } from "../../testing/mount";
import { formatActionNotification } from "../notifications";
import { notificationDecision } from "../notifications/decision";
import { actionRequest } from "../testing/proto_fixtures";
import { rpcInvocation } from "../testing/rpc_fixtures";

async function open(): Promise<void> {
  const log = actionRequest({
    action: { group: "kubernetes_admin", name: "pods_log" },
    title: "Check the test worker's last restart",
    description: "Look for the startup failure.",
    arguments: { name: "worker-0", namespace: "test-jobs", container: "runner", previous: true, tail: 50 },
  });
  const { group, name, rpcMethod, args } = rpcInvocation(EnvironmentService.method.listEnvironments, {
    limit: 25,
    pageToken: "fake-page-token",
  });
  const list = actionRequest({
    action: { group, name },
    rpcMethod,
    arguments: args,
    title: "Review the test inventory",
  });
  list.executionProfile = create(ExecutionProfileSchema, {
    id: "test-inventory",
    mode: ExecutionProfileMode.ACTION_SERVICE,
  });
  const notices = await Promise.all(
    [log, list].map(async (request) => {
      const content = await formatActionNotification(request);
      const decision = notificationDecision(request);
      const canDecide = decision !== undefined && request.executionProfile !== undefined;
      return {
        id: request.action?.name,
        title: content.title,
        body: canDecide
          ? (decision.body ?? content.text)
          : `${decision?.body ?? content.text}\nOpen Agentplane to review the full request.`,
        canDecide,
      };
    })
  );
  mount(
    <Stack component="main" aria-label="Notification text samples" p="md" maw="38rem" mx="auto">
      {notices.map(({ id, title, body, canDecide }) => (
        <Paper component="article" key={id} withBorder p="md">
          <Stack gap="xs">
            <Text fw={600}>{title}</Text>
            <Text size="sm" style={{ whiteSpace: "pre-line" }}>
              {body}
            </Text>
            {canDecide && (
              <Group gap="xs">
                <Button size="compact-sm">Approve</Button>
                <Button size="compact-sm" variant="subtle">
                  Deny
                </Button>
              </Group>
            )}
          </Stack>
        </Paper>
      ))}
    </Stack>
  );
}

declare global {
  interface Window {
    openApprovalNotices: typeof open;
  }
}
window.openApprovalNotices = open;
