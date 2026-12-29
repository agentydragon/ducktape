import { type ReactNode } from "react";

import { appActionRendering } from "../rendering/index";
import * as harness from "./harness";

/** Mount an Action test with the real application renderer registry. */
export function mount(node: ReactNode): Promise<HTMLDivElement> {
  return harness.mount(node, appActionRendering);
}

/** Mount a live Action view with pending requests and the real application renderer registry. */
export async function renderLive(
  node: ReactNode,
  pending: Parameters<typeof harness.sendActionRequests>[0] = []
): Promise<HTMLDivElement> {
  const container = await mount(node);
  await harness.sendActionRequests(pending);
  return container;
}
