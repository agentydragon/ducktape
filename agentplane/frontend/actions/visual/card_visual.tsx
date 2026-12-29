import "@mantine/core/styles.css";
import "../../shell/shell.css";

import type { JsonValue } from "@bufbuild/protobuf";
import { Box } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";

import { registerRoutes } from "../../testing/fetch_mock";
import { mount } from "../../testing/mount";
import { createAppQueryClient } from "../../transport/query";
import { ActionHistoryCard } from "../history";
import { ActionRendering, ActionRenderingContext, type ActionRegistry } from "../rendering/dispatch";
import { gmailPresentationGroup } from "../rendering/gmail";
import { kubernetesAdminPresentationGroup } from "../rendering/kubernetes_admin/index";
import { sandboxPresentationGroup } from "../rendering/sandbox";
import { sshPresentationGroup } from "../rendering/ssh/index";
import { ActionRequestsContext, PendingActionCard } from "../requests";
import {
  actionIntegrationSummaryRoutes,
  actionReceipt,
  SSH_PENDING_ACTION,
  type ActionArguments,
  type ActionKey,
} from "../testing/visual_fixtures";

// These cases exercise recorded calls without supplemental server previews.
registerRoutes(...actionIntegrationSummaryRoutes(() => null));

const registry: ActionRegistry = new Map([
  gmailPresentationGroup,
  kubernetesAdminPresentationGroup,
  sandboxPresentationGroup,
  sshPresentationGroup,
]);

function mountCard(width: number, card: ReactNode): void {
  mount(
    <MemoryRouter>
      <QueryClientProvider client={createAppQueryClient()}>
        <ActionRenderingContext.Provider value={new ActionRendering(registry)}>
          <Box data-action-card w={width} mx="auto">
            {card}
          </Box>
        </ActionRenderingContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>
  );
}

export const cardGallery = {
  mountSshApproval(width: number): void {
    const actions = {
      requests: [SSH_PENDING_ACTION],
      loading: false,
      stream: null,
      applyDecision: () => {
        throw new Error("Action presentation fixtures do not execute decisions.");
      },
    };
    mountCard(
      width,
      <ActionRequestsContext.Provider value={actions}>
        <PendingActionCard request={SSH_PENDING_ACTION} />
      </ActionRequestsContext.Provider>
    );
  },
  mountReceipt(width: number, action: ActionKey, args: ActionArguments, result: JsonValue, compact: boolean): void {
    const receipt = actionReceipt(action, args, result);
    if (action.group === "sandbox") receipt.title = `Review ${action.name} result`;
    mountCard(width, <ActionHistoryCard request={receipt} mcp={action.group !== "sandbox"} compact={compact} />);
  },
};
declare global {
  interface Window {
    cardGallery: typeof cardGallery;
  }
}
window.cardGallery = cardGallery;
