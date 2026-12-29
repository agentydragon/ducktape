import { type ReactNode } from "react";

import { appActionRendering } from "../rendering/index";
import { mount, sendActionRequests } from "./harness";

/** Mount an Action test with the real application renderer registry. */
export function mountWithAppActionRendering(node: ReactNode): Promise<HTMLDivElement> {
  return mount(node, appActionRendering);
}

/** Mount a live Action view with pending requests and the real application renderer registry. */
export async function renderLiveWithAppActionRendering(
  node: ReactNode,
  pending: Parameters<typeof sendActionRequests>[0] = []
): Promise<HTMLDivElement> {
  const container = await mount(node, appActionRendering);
  await sendActionRequests(pending);
  return container;
}
