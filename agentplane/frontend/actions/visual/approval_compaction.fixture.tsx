import "@mantine/core/styles.css";
import "../../shell/shell.css";

import { Box, Button, Code, Group, Paper, Stack, Text } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import type { JSX, ReactNode } from "react";
import { MemoryRouter } from "react-router";

import { registerRoutes } from "../../testing/fetch_mock";
import { mount } from "../../testing/mount";
import { createAppQueryClient } from "../../transport/query";
import { ShellCommandSummary } from "../../ui/shell_command_view";
import { ActionRendering, ActionRenderingContext, type ActionRegistry } from "../rendering/dispatch";
import { githubPresentationGroup } from "../rendering/github/index";
import { gmailPresentationGroup } from "../rendering/gmail";
import { kubernetesAdminPresentationGroup } from "../rendering/kubernetes_admin/index";
import { ActionDecisionButtons, ActionRequestsContext } from "../requests";
import { UnrecordedExecutionPrincipal } from "../selected_principal";
import { PendingActionList } from "../sidebar";
import {
  actionIntegrationSummaryRoutes,
  actionPreview,
  type ActionArguments,
  type ActionKey,
} from "../testing/visual_fixtures";

type Option = "read" | "issue" | "command";

const registry: ActionRegistry = new Map([
  gmailPresentationGroup,
  githubPresentationGroup,
  kubernetesAdminPresentationGroup,
]);
const rendering = new ActionRendering(registry);

const query = "budget review";
const issueRepo = { owner: "test-demo", repo: "test-repo" };
const pod = { namespace: "test-apps", name: "test-cache-worker", container: "worker" };
const script = [
  "printf '%s\\n' 'example'",
  "printf '%s\\n' 'cache is ready'",
  "printf '%s\\n' 'health is good'",
  "printf '%s\\n' 'done'",
].join("\n");
registerRoutes(
  ...actionIntegrationSummaryRoutes(() => ({
    "shell-command-preview": { preview: { program: "sh -c", shellText: script, changed: false } },
  }))
);

function FakeDecisions({ title }: { title: string }): JSX.Element {
  return <ActionDecisionButtons deciding={false} shownBy={() => {}} onDecide={() => {}} size="xs" title={title} />;
}

function Card({ label, target, children }: { label: string; target: string; children: ReactNode }): JSX.Element {
  return (
    <Paper withBorder p="sm" radius="md">
      <Stack gap={4}>
        <Text size="sm" c="blue" fw={700}>
          {label}
        </Text>
        <Code style={{ alignSelf: "flex-start", whiteSpace: "normal", overflowWrap: "anywhere" }}>{target}</Code>
        {children}
      </Stack>
    </Paper>
  );
}

function ProposedDecisions({ title }: { title: string }): JSX.Element {
  return (
    <Stack gap={4}>
      <UnrecordedExecutionPrincipal />
      <Group gap="xs">
        <FakeDecisions title={title} />
        <Button size="compact-xs" variant="subtle">
          Full details
        </Button>
      </Group>
    </Stack>
  );
}

interface Example {
  title: string;
  action: ActionKey;
  args: ActionArguments;
  proposed: ReactNode;
}

const repo = issueRepo.owner + "/" + issueRepo.repo;
const examples: Record<Option, readonly Example[]> = {
  read: [
    {
      title: "Search Gmail threads",
      action: { group: "gmail", name: "threads_list", presentationContract: "gmail.threads_list" },
      args: { q: query },
      proposed: (
        <Card label="Search Gmail threads" target="Gmail mailbox">
          <Text size="xs">Query: {query}</Text>
          <ProposedDecisions title="Search Gmail threads" />
        </Card>
      ),
    },
    {
      title: "List Kubernetes namespaces",
      action: { group: "kubernetes_admin", name: "namespaces_list" },
      args: {},
      proposed: (
        <Card label="List Kubernetes namespaces" target="Cluster-wide">
          <ProposedDecisions title="List Kubernetes namespaces" />
        </Card>
      ),
    },
  ],
  issue: [
    {
      title: "Close issue #42",
      action: { group: "github", name: "issue_write", presentationContract: "github.issue_write" },
      args: { ...issueRepo, method: "update", issue_number: 42, state: "closed", state_reason: "completed" },
      proposed: (
        <Card label="Update issue #42" target={repo}>
          <Text size="xs">Close as completed</Text>
          <ProposedDecisions title="Update issue #42" />
        </Card>
      ),
    },
    {
      title: "Edit issue #43 body",
      action: { group: "github", name: "issue_write", presentationContract: "github.issue_write" },
      args: {
        ...issueRepo,
        method: "update",
        issue_number: 43,
        body: "Record the example check result and its follow-up.",
      },
      proposed: (
        <Card label="Update issue #43" target={repo}>
          <Text size="xs">Changes the issue body</Text>
          <Group>
            <Button size="xs" variant="light">
              Review full change
            </Button>
          </Group>
        </Card>
      ),
    },
  ],
  command: [
    {
      title: "Run test command in Pod",
      action: { group: "kubernetes_admin", name: "pods_exec", presentationContract: "shell.pods_exec" },
      args: { ...pod, command: ["sh", "-c", script] },
      proposed: (
        <Card label="Run command in Pod" target={pod.namespace + "/" + pod.name}>
          <Text size="xs">
            Container <strong>{pod.container}</strong>
          </Text>
          <ShellCommandSummary text={script} redrawn={{ text: script, program: "sh -c", changed: false }} />
          <Group>
            <Button size="xs" variant="light">
              Review full command
            </Button>
          </Group>
        </Card>
      ),
    },
  ],
};

function Today({ example, index }: { example: Example; index: number }): JSX.Element {
  const pending = actionPreview(example.action, example.args);
  pending.id = "70000000-0000-4000-8000-00000000001" + index;
  pending.title = example.title;
  pending.description = undefined;
  const actions = {
    requests: [pending],
    loading: false,
    stream: null,
    applyDecision: () => {
      throw new Error("Proposal fixtures do not execute decisions.");
    },
  };
  return (
    <ActionRequestsContext.Provider value={actions}>
      <PendingActionList pending={actions.requests} />
    </ActionRequestsContext.Provider>
  );
}

declare global {
  interface Window {
    mountApprovalCompaction(option: Option, cardWidth: number): void;
  }
}

window.mountApprovalCompaction = (option, cardWidth) =>
  mount(
    <MemoryRouter>
      <QueryClientProvider client={createAppQueryClient()}>
        <ActionRenderingContext.Provider value={rendering}>
          <Stack gap="sm" p={8}>
            {examples[option].map((example, index) => (
              <Stack key={example.title} gap="xs" aria-label={example.title} role="region">
                <Box data-card="before" w={cardWidth}>
                  <Today example={example} index={index} />
                </Box>
                <Box data-card="after" w={cardWidth}>
                  {example.proposed}
                </Box>
              </Stack>
            ))}
          </Stack>
        </ActionRenderingContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>
  );
