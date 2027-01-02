import { expect } from "playwright/test";
import { ThreadService } from "../../../thread_service/api/threads_pb";
import { mobile, visual } from "../../../../testing/frontend_visual/visual_page";
import { mountExample, presentations, rpcExample } from "./presentation_cases";

const methods = ThreadService.method;
const threadId = "91000000-0000-4000-8000-000000000001";
const threadLabel = threadId.slice(0, 8);
const messageId = "91000000-0000-4000-8000-000000000002";
const pendingThreadInventory = rpcExample(methods.listThreads, {
  copy: { title: "Find earlier review conversations", description: "Inspect the visible Thread inventory." },
  scopedRead: true,
  arguments: { includeClosed: true, limit: 5 },
  result: { threads: [{ threadId }] },
  compact: ["including closed Threads"],
  resultText: threadLabel,
  async checkResult(surface) {
    await expect(surface.getByRole("link", { name: threadLabel, exact: true })).toHaveAttribute(
      "href",
      `/threads/${threadId}`
    );
  },
  compactCardExpands: false,
});

presentations("threads", [
  pendingThreadInventory,
  rpcExample(methods.readThread, {
    copy: {
      title: "Read the review conversation",
      description: "Inspect the retained messages of the selected Thread.",
    },
    scopedRead: true,
    compact: [threadLabel],
    async checkCompact(sidebar) {
      const link = sidebar.getByRole("link", { name: threadLabel, exact: true });
      await expect(link).toHaveAttribute("href", `/threads/${threadId}`);
      await expect(link.locator("svg")).toBeVisible();
    },
    arguments: { threadId, limit: 5 },
    result: { messages: [{ messageId, revision: 1n }] },
    resultText: "Returned one message.",
    compactCardExpands: false,
  }),
  rpcExample(methods.readThreadMessage, {
    copy: { title: "Check the review note", description: "Read one message in the review conversation." },
    scopedRead: true,
    compact: [messageId, threadLabel],
    arguments: { threadId, messageId },
    result: { message: { messageId, revision: 2n } },
    resultText: "Returned revision 2.",
    compactCardExpands: false,
  }),
]);

visual("pending Thread inventory with recorded arguments", "both", async (page, capture, viewport) => {
  // Mount the generic Action card from before the Thread renderer with the same request.
  await mountExample(
    page,
    viewport.width,
    "threads",
    pendingThreadInventory.name,
    pendingThreadInventory.arguments,
    pendingThreadInventory.result,
    null,
    "",
    undefined,
    pendingThreadInventory.copy
  );
  const card = page.locator("[data-action-visual=sidebar]");
  await expect(card.getByRole("button", { name: /^Expand / })).toBeVisible();
  await expect(card.getByRole("button", { name: /^(Approve|Deny) / })).toHaveCount(0);
  const screen = viewport.width === mobile.width ? "mobile" : "desktop";
  await capture({ target: card, label: `threads.ListThreads · ${screen} · recorded-arguments card` });
});
