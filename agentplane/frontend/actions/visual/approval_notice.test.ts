import { expect } from "playwright/test";
import { vi } from "vitest";
import type {} from "./approval_notice.fixture";
import { visual } from "../../../../testing/frontend_visual/visual_page";

// Match the other approval visual tests: this also covers Chromium startup and capture.
vi.setConfig({ testTimeout: 60000 });

visual("test_compact_approval_notification_text", "both", async (page, capture) => {
  await page.evaluate(() => window.openApprovalNotices());
  const samples = page.getByRole("main", { name: "Notification text samples" });
  await expect(
    samples.getByText(/View logs for Pod test-jobs\/worker-0, container runner, previous run/)
  ).toBeVisible();
  await expect(samples.getByRole("button", { name: "Approve" })).toBeVisible();
  await expect(samples.getByRole("button", { name: "Deny" })).toBeVisible();
  await expect(samples.getByText(/All eligible environments/)).toBeVisible();
  await expect(samples).not.toContainText("50 lines");
  await expect(samples).not.toContainText("fake-page-token");
  await capture({ target: samples });
});
