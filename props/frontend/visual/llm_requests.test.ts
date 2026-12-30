import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./llm_requests.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function openJsonDisclosures(page: Page) {
  const request = page.locator("#shot > div > details[open]");
  await expect(request).toHaveCount(1);
  for (const summary of await request.locator("details summary").filter({ hasText: "Raw" }).all())
    await summary.click();
  await request.locator("summary").filter({ hasText: "Request params" }).click();
  await request.locator("summary").filter({ hasText: "Response details" }).click();
  // Pick the last block by its `JsonCode` wrapper: the response details editor mounts a frame after
  // its disclosure opens, and until then `.ui-code-block` resolves to the Raw editor above it, whose
  // own `overflow-auto` box the scroll would then shift by its padding.
  const lastJson = request.locator(".props-json-code").last();
  await lastJson.scrollIntoViewIfNeeded();
  await expect(lastJson.locator(".cm-content")).toBeVisible();
}

visual("LLMRequests", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.llmRequests.mountResponses());
  await expect(page.locator("#shot details[open]").first()).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

visual("LLMRequestsToolCall", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.llmRequests.mountToolCall());
  await expect(page.locator("#shot details[open]").first()).toBeVisible();
  await capture({ target: page.locator("#shot") });
});

for (const colorScheme of ["light", "dark"] as const) {
  visual(`LLMRequestsToolCallJsonDisclosures[${colorScheme}]`, { ...VIEWPORT, colorScheme }, async (page, capture) => {
    await page.evaluate(() => window.llmRequests.mountToolCall());
    await openJsonDisclosures(page);
    await capture({ target: page.locator("#shot") });
  });
}

visual("LLMRequestsChatCompletions", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.llmRequests.mountChatCompletions());
  const shot = page.locator("#shot");
  await expect(shot.locator("details[open]")).toHaveCount(2);
  await expect(shot.getByText("Chat Request JSON")).toHaveCount(2);
  await expect(shot.getByText("Chat Response JSON")).toBeVisible();
  await expect(shot.getByText("Error Response", { exact: true })).toBeVisible();
  await expect(shot.locator(".ui-code-block .cm-content")).toHaveCount(4);
  await capture({ target: shot });
});

visual("LLMRequestsAnthropic", VIEWPORT, async (page, capture) => {
  await page.evaluate(() => window.llmRequests.mountAnthropic());
  const shot = page.locator("#shot");
  await expect(shot.locator("details[open]")).toHaveCount(1);
  await expect(shot.getByText("Anthropic Request JSON")).toBeVisible();
  await expect(shot.getByText("Anthropic Response JSON")).toBeVisible();
  const sections = shot.locator(".p-4.space-y-3");
  await expect(sections).toHaveCount(2);
  await capture({ checkpoint: "request", target: sections.nth(0) });
  await sections.nth(1).scrollIntoViewIfNeeded();
  await expect(shot.locator(".ui-code-block .cm-content")).toHaveCount(2);
  await capture({ checkpoint: "response", target: sections.nth(1) });
});
