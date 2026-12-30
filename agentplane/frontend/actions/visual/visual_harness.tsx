import { registerRoutes } from "../../testing/fetch_mock";
import "@mantine/core/styles.css";

import type { JsonValue } from "@bufbuild/protobuf";
import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { ActionRenderingContext, ActionRendering, type ActionRegistry } from "../rendering/dispatch";
import type { ActionPresentation } from "../rendering/presentation";
import { ActionPresentationsVisual } from "./action_presentations_visual";
// Action decision buttons use the shell stylesheet at desktop widths.
import "../../shell/shell.css";
import {
  actionIntegrationSummaryRoutes,
  actionPreview,
  actionReceipt,
  type ActionArguments,
  type ActionKey,
} from "../testing/visual_fixtures";
import { mount } from "../../testing/mount";

declare global {
  interface Window {
    actionGallery: ActionControls;
  }
}
interface ActionControls {
  actionRendererKeys(): string[];
  showActionPreview(action: ActionKey, args: ActionArguments, summaries: Record<string, JsonValue> | null): void;
  showActionReceipt(action: ActionKey, args: ActionArguments, result: JsonValue): void;
  mountActionPresentations(sidebarWidth: number, detailWidth: number, mcp: boolean): void;
}

export function installActionVisuals(registry: ActionRegistry): void {
  const rendering = new ActionRendering(registry);
  let pending: ActionRequest | undefined;
  let receipt: ActionRequest | undefined;
  let integrationSummaries: Record<string, JsonValue> | null = null;
  registerRoutes(...actionIntegrationSummaryRoutes(() => integrationSummaries));

  window.actionGallery = {
    actionRendererKeys(): string[] {
      return Array.from(registry, ([group, renderers]) => {
        // Fixtures use the legacy group key where one exists. Count its RPC renderers only once.
        if (
          group.startsWith("/") &&
          Array.from(registry).some(([key, map]) => !key.startsWith("/") && map === renderers)
        )
          return [];
        const seen = new Set<ActionPresentation>();
        return Array.from(renderers, ([name, renderer]) => {
          if (seen.has(renderer)) return undefined;
          seen.add(renderer);
          return `${group}.${name}`;
        }).filter((key): key is string => key !== undefined);
      }).flat();
    },
    showActionPreview(action: ActionKey, args: ActionArguments, summaries: Record<string, JsonValue> | null): void {
      pending = actionPreview(action, args);
      integrationSummaries = summaries;
    },
    showActionReceipt(action: ActionKey, args: ActionArguments, result: JsonValue): void {
      receipt = actionReceipt(action, args, result);
    },
    mountActionPresentations(sidebarWidth: number, detailWidth: number, mcp: boolean): void {
      if (pending === undefined || receipt?.execution === undefined) {
        throw new Error("Seed a pending Action and a receipt before mounting their presentations.");
      }
      mount(
        <ActionRenderingContext.Provider value={rendering}>
          <ActionPresentationsVisual
            pending={pending}
            receipt={receipt}
            sidebarWidth={sidebarWidth}
            detailWidth={detailWidth}
            mcp={mcp}
          />
        </ActionRenderingContext.Provider>
      );
    },
  };
}
