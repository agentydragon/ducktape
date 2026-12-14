import type { ReactNode } from "react";

import { type Mounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { TopbarContext } from "../shell/topbar";

/** Supply the shell's portal slots to a page mounted without the app shell. */
export async function mountWithTopbar(node: ReactNode): Promise<Mounted & { title: HTMLDivElement }> {
  const slots = { title: document.createElement("div"), actions: document.createElement("div") };
  const page = (content: ReactNode) => <TopbarContext.Provider value={slots}>{content}</TopbarContext.Provider>;
  const view = await mountWithMantine(page(node));
  // React clears pre-existing children on its first commit.
  view.container.append(slots.title, slots.actions);
  return { ...view, title: slots.title, rerender: (next) => view.rerender(page(next)) };
}
