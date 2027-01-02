import { expect } from "playwright/test";
import { type Example, presentations } from "./presentation_cases";

const labeledRead = {
  summaries: { "gmail-resource-summaries": { labels: [{ id: "Label_19", title: "Deployments/Reviewed" }] } },
  async checkResult(receipt) {
    await expect(receipt).toContainText("Inbox, Deployments/Reviewed, Label_99");
    await expect(receipt).not.toContainText("Label_19");
  },
  async checkRaw(receipt, _history, example) {
    const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
    await rawSwitch.press("Space");
    await expect(rawSwitch).toBeChecked();
    const rawResult = receipt.getByTestId("action-execution-outcome");
    if (example.name === "threads_get") {
      await rawResult.getByRole("button", { name: "Show more", exact: true }).click();
      await expect(rawResult.getByRole("button", { name: "Payload", exact: true })).toHaveAttribute(
        "aria-expanded",
        "true"
      );
      await rawResult.evaluate((element) => element.scrollIntoView({ block: "end" }));
    }
    await expect(rawResult).toContainText('"Label_19"');
    await expect(rawResult).toContainText('"Label_99"');
  },
} satisfies Partial<Example>;

presentations("gmail", [
  {
    name: "drafts_create",
    arguments: {
      to: ["owner@example.com"],
      cc: ["reviewer@example.com"],
      bcc: ["archive@example.com"],
      subject: "Deployment review",
      body: "Please review the deployment.\nReply with any blockers.",
      thread_id: "thread-123",
    },
    result: { id: "draft-123", message: { id: "message-123", threadId: "thread-123" } },
    resultText: "Saved as an unsent draft.",
    livePreview: [
      "gmail-thread-summaries",
      { threads: [{ threadId: "thread-123", subject: "Deployment correspondence" }] },
      "Deployment correspondence",
    ],
  },
  {
    name: "threads_list",
    arguments: { q: "from:deployments@example.com", labelIds: ["INBOX"], maxResults: 5, includeSpamTrash: true },
    result: {
      threads: [{ id: "thread-123", snippet: "Deployment review requested" }],
      resultSizeEstimate: 1,
      nextPageToken: "test-continuation",
    },
    resultText: "More threads available.",
  },
  {
    name: "threads_modify_labels",
    approval: "expanded",
    compact: ["Reviewed", "Needs review"],
    async checkCompact(sidebar) {
      const thread = sidebar.getByRole("link", { name: "Deployment review", exact: true });
      await expect(thread).toHaveAttribute("href", "https://mail.google.com/mail/u/0/#all/thread-123");
      await expect(sidebar).not.toContainText("Creates missing labels");
    },
    async beforeExpand(sidebar, isMobile) {
      const page = sidebar.page();
      const disclosure = sidebar.getByRole("button", { name: "Expand ", exact: false });
      const collapse = sidebar.getByRole("button", { name: "Collapse ", exact: false });
      const thread = sidebar.getByRole("link", { name: "Deployment review", exact: true });
      const gmailUrl = "https://mail.google.com/mail/u/0/#all/thread-123";
      await page.context().route("https://mail.google.com/**", (route) => route.fulfill({ body: "Gmail fixture" }));
      await thread.focus();
      await expect(thread).toBeFocused();
      const popupInfo = page.waitForEvent("popup");
      if (isMobile) {
        await thread.click();
      } else {
        await thread.press("Enter");
      }
      const popup = await popupInfo;
      await expect(popup).toHaveURL(gmailUrl);
      await popup.close();
      await expect(disclosure).toHaveAttribute("aria-expanded", "false");
      await disclosure.press("Enter");
      await expect(collapse).toHaveAttribute("aria-expanded", "true");
      await collapse.press("Enter");
    },
    async checkPending(pending) {
      const subjectLink = pending.getByRole("link", { name: "Deployment review", exact: true });
      await expect(subjectLink).toHaveAttribute("href", "https://mail.google.com/mail/u/0/#all/thread-123");
      await expect(subjectLink).toHaveAttribute("target", "_blank");
    },
    arguments: { thread_ids: ["thread-123"], add: ["Reviewed"], remove: ["Needs review"] },
    result: {
      thread_count: 1,
      added: [{ id: "Label_17", name: "Reviewed" }],
      removed: [{ id: "Label_14", name: "Needs review" }],
    },
    resultText: "Updated labels on 1 thread.",
    livePreview: [
      "gmail-thread-summaries",
      { threads: [{ threadId: "thread-123", subject: "Deployment review" }] },
      "Deployment review",
    ],
  },
  {
    name: "drafts_get",
    compact: ["demo-draft", "Includes message bodies"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { id: "demo-draft" },
    result: {
      id: "demo-draft",
      message: {
        id: "demo-message",
        threadId: "demo-thread",
        labelIds: ["INBOX", "UNREAD"],
        payload: {
          mimeType: "text/plain",
          headers: [
            { name: "Subject", value: "Deployment approval" },
            { name: "From", value: "Release bot <deployments@example.com>" },
            { name: "To", value: "reviewer@example.com" },
            { name: "Date", value: "Thu, 19 Nov 2026 19:00:00 +0000" },
          ],
          body: { data: "VGhlIHN0YWdpbmcgZGVwbG95bWVudCBwYXNzZWQu" },
        },
      },
    },
    resultText: "Unsent draft",
  },
  {
    name: "drafts_list",
    arguments: { q: "subject:deployment", maxResults: 10 },
    result: {
      drafts: [{ id: "demo-draft", message: { id: "demo-message", threadId: "demo-thread" } }],
      resultSizeEstimate: 1,
      nextPageToken: "opaque-drafts-page",
    },
    resultText: "More drafts available.",
  },
  {
    name: "drafts_update",
    arguments: {
      draft_id: "demo-draft",
      to: ["release-reviewer@example.com"],
      subject: "Revised deployment approval",
      body: "Please approve the revised deployment.",
    },
    result: { id: "demo-draft", message: { id: "updated-message" } },
    resultText: "Saved as an unsent draft.",
  },
  { name: "drafts_delete", arguments: { draft_id: "demo-draft" }, result: null, resultText: "Unsent draft deleted." },
  {
    name: "threads_get",
    ...labeledRead,
    compact: ["demo-thread", "Includes message bodies"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { id: "demo-thread", format: "full" },
    result: {
      id: "demo-thread",
      messages: [
        {
          id: "demo-message",
          threadId: "demo-thread",
          labelIds: ["INBOX", "Label_19", "Label_99"],
          payload: {
            mimeType: "text/plain",
            headers: [
              { name: "Subject", value: "Deployment approval" },
              { name: "From", value: "Release bot <deployments@example.com>" },
              { name: "To", value: "reviewer@example.com" },
              { name: "Date", value: "Thu, 19 Nov 2026 19:00:00 +0000" },
            ],
            body: { data: "VGhlIHN0YWdpbmcgZGVwbG95bWVudCBwYXNzZWQu" },
          },
        },
      ],
    },
    resultText: "The staging deployment passed.",
  },
  {
    name: "messages_get",
    ...labeledRead,
    compact: ["demo-message", "Headers and labels only"],
    expanded: ["Requested headers"],
    approval: "compact",
    arguments: { id: "demo-message", format: "metadata", metadataHeaders: ["Subject", "From"] },
    result: {
      id: "demo-message",
      threadId: "demo-thread",
      labelIds: ["INBOX", "Label_19", "Label_99"],
      payload: {
        headers: [
          { name: "Subject", value: "Deployment notice metadata" },
          { name: "From", value: "Release bot <deployments@example.com>" },
        ],
      },
    },
    resultText: "Deployment notice metadata",
  },
  {
    name: "labels_list",
    arguments: {},
    result: {
      labels: [
        { id: "INBOX", name: "INBOX", type: "system" },
        {
          id: "Label_19",
          name: "Deployments/Reviewed",
          type: "user",
          threadsTotal: 3,
          threadsUnread: 0,
          labelListVisibility: "labelShowIfUnread",
          messageListVisibility: "show",
        },
      ],
    },
    resultText: "Deployments/Reviewed",
    compactCardExpands: false,
  },
  {
    name: "labels_get",
    compact: ["Label_19"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { id: "Label_19" },
    result: {
      id: "Label_19",
      name: "Deployments/Reviewed",
      type: "user",
      threadsTotal: 3,
      threadsUnread: 0,
      labelListVisibility: "labelShowIfUnread",
      messageListVisibility: "show",
    },
    resultText: "3 total, 0 unread",
  },
  {
    name: "labels_create",
    arguments: { name: "Deployments/Reviewed", label_list_visibility: "labelShowIfUnread" },
    result: {
      id: "Label_19",
      name: "Deployments/Reviewed",
      type: "user",
      threadsTotal: 3,
      threadsUnread: 0,
      labelListVisibility: "labelShowIfUnread",
      messageListVisibility: "show",
    },
    resultText: "Gmail created the label.",
    compactCardExpands: false,
  },
  {
    name: "labels_patch",
    arguments: { label_id: "Label_19", label_list_visibility: "labelShowIfUnread" },
    result: {
      id: "Label_19",
      name: "Deployments/Reviewed",
      type: "user",
      threadsTotal: 3,
      threadsUnread: 0,
      labelListVisibility: "labelShowIfUnread",
      messageListVisibility: "show",
    },
    resultText: "Gmail saved the label changes.",
    livePreview: [
      "gmail-resource-summaries",
      { labels: [{ id: "Label_19", title: "Deployments/Reviewed" }] },
      "Deployments/Reviewed",
    ],
  },
  { name: "labels_delete", arguments: { label_id: "Label_19" }, result: null, resultText: "Label deleted." },
  {
    name: "filters_list",
    arguments: {},
    result: {
      filter: [
        {
          id: "demo-filter",
          criteria: {
            from: "deployments@example.com",
            subject: "Staging",
            negatedQuery: "is:starred",
            hasAttachment: true,
            size: 2000,
            sizeComparison: "larger",
          },
          action: { addLabelIds: ["STARRED"], removeLabelIds: ["INBOX"], forward: "archive@example.com" },
        },
      ],
    },
    resultText: "archive@example.com",
    compactCardExpands: false,
  },
  {
    name: "filters_get",
    compact: ["demo-filter"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { id: "demo-filter" },
    result: {
      id: "demo-filter",
      criteria: {
        from: "deployments@example.com",
        subject: "Staging",
        negatedQuery: "is:starred",
        hasAttachment: true,
        size: 2000,
        sizeComparison: "larger",
      },
      action: { addLabelIds: ["STARRED"], removeLabelIds: ["INBOX"], forward: "archive@example.com" },
    },
    resultText: "archive@example.com",
  },
  {
    name: "filters_create",
    arguments: {
      criteria: {
        from: "deployments@example.com",
        subject: "Staging",
        negatedQuery: "is:starred",
        hasAttachment: true,
        size: 2000,
        sizeComparison: "larger",
      },
      action: { addLabelIds: ["STARRED"], removeLabelIds: ["INBOX"], forward: "archive@example.com" },
    },
    result: {
      id: "demo-filter",
      criteria: {
        from: "deployments@example.com",
        subject: "Staging",
        negatedQuery: "is:starred",
        hasAttachment: true,
        size: 2000,
        sizeComparison: "larger",
      },
      action: { addLabelIds: ["STARRED"], removeLabelIds: ["INBOX"], forward: "archive@example.com" },
    },
    resultText: "Gmail created the filter.",
  },
  { name: "filters_delete", arguments: { filter_id: "demo-filter" }, result: null, resultText: "Filter deleted." },
]);
