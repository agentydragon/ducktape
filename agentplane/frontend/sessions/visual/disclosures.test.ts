import { vi } from "vitest";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import { mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type { DisclosureVisualProps } from "./disclosures_entry";

vi.setConfig({ testTimeout: 30000 });

declare global {
  interface Window {
    mountDisclosure(props: DisclosureVisualProps): void;
  }
}

const scroll = "[data-disclosure-demo-scroll]";
const main = ".demo-main .ui-disclosure-item > .ui-disclosure-heading";
const outer = ".demo-outer > .ui-disclosure-item > .ui-disclosure-heading";
const inner = ".demo-inner > .ui-disclosure-item > .ui-disclosure-heading";
const output = ".demo-output > .ui-disclosure-item > .ui-disclosure-heading";

async function box(page: Page, selector: string) {
  const bounds = await page.locator(selector).boundingBox();
  if (!bounds) throw new Error("Missing box for " + selector);
  return bounds;
}

async function top(page: Page, heading: string) {
  return (await box(page, heading)).y - (await box(page, scroll)).y;
}

async function at(page: Page, heading: string, offset: number) {
  expect(Math.abs((await top(page, heading)) - offset), heading).toBeLessThanOrEqual(4);
}

async function released(page: Page, heading: string) {
  const bounds = await box(page, heading);
  expect(bounds.y + bounds.height, heading).toBeLessThanOrEqual((await box(page, scroll)).y + 1);
}

async function scrollTo(page: Page, target: string, offset: number) {
  // Position ordinary copy, not a heading that may already be stuck.
  await page.locator(target === output ? output : '[data-demo-target="' + target + '"]').evaluate(
    (el, { scroll, offset }) => {
      const viewport = el.closest(scroll);
      if (!viewport) throw new Error("Missing scroll viewport");
      viewport.scrollTop = 0;
      viewport.scrollTop = Math.max(0, el.getBoundingClientRect().top - viewport.getBoundingClientRect().top - offset);
    },
    { scroll, offset }
  );
  await waitForStable(page);
  expect(await page.locator(scroll).evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
}

function disclosure(name: string, props: DisclosureVisualProps, check: (page: Page) => Promise<void>) {
  visual(name, mobile, async (page, capture) => {
    await page.evaluate((props) => window.mountDisclosure(props), props);
    const headings = props.nested ? (props.toolOutput ? [outer, inner, output] : [outer, inner]) : [main];
    for (const heading of headings) await page.locator(heading).waitFor({ state: "attached" });
    await waitForStable(page);
    await check(page);
    await capture();
  });
}

disclosure("test_collapsed_disclosure[mobile]", { open: false }, async (page) => {
  await expect(page.locator(".demo-main .ui-disclosure-summary")).toHaveAttribute("aria-expanded", "false");
  await expect(page.locator(main)).toHaveAttribute("data-expanded", "false");
  expect(await page.locator(scroll).evaluate((el) => el.scrollTop)).toBe(0);
});

disclosure("test_short_disclosure_fits[mobile]", { short: true }, async (page) => {
  await expect(page.locator(".demo-main .ui-disclosure-summary")).toHaveAttribute("aria-expanded", "true");
  expect(await page.locator(scroll).evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(false);
  await expect(page.locator(main)).toHaveAttribute("data-expanded", "true");
});

disclosure("test_long_disclosure_before_sticking[mobile]", {}, async (page) => {
  await expect(page.locator(".demo-main .ui-disclosure-summary")).toHaveAttribute("aria-expanded", "true");
  expect(await page.locator(scroll).evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  expect(await page.locator(scroll).evaluate((el) => el.scrollTop)).toBe(0);
  const y = await top(page, main);
  expect(y).toBeGreaterThan(0);
  expect(y).toBeLessThan((await box(page, scroll)).height * 0.6);
});

disclosure("test_long_disclosure_sticks[mobile]", {}, async (page) => {
  await expect(page.locator(main)).toHaveAttribute("data-expanded", "true");
  await scrollTo(page, "long-paragraph", 64);
  await at(page, main, 0);
});

disclosure("test_disclosure_releases_after_content[mobile]", { followingSection: true }, async (page) => {
  await scrollTo(page, "following-disclosure", 64);
  await released(page, main);
});
disclosure("test_nested_parent_sticks_before_child[mobile]", { nested: true }, async (page) => {
  const height = (await box(page, outer)).height;
  await scrollTo(page, "outer-paragraph", height + 8);
  await at(page, outer, 0);
  const y = await top(page, inner);
  expect(y).toBeGreaterThan(height + 4);
  expect(y).toBeLessThan((await box(page, scroll)).height);
});

for (const wrappedHeadings of [false, true]) {
  disclosure(
    "test_nested_headings_stack[" + (wrappedHeadings ? "wrapped" : "short") + "-mobile]",
    { nested: true, wrappedHeadings },
    async (page) => {
      for (const heading of [outer, inner])
        await expect(page.locator(heading)).toHaveAttribute("data-expanded", "true");
      const height = (await box(page, outer)).height;
      await scrollTo(page, "nested-paragraph", height + (await box(page, inner)).height + 16);
      await at(page, outer, 0);
      await at(page, inner, height);
      if (wrappedHeadings)
        for (const heading of [outer, inner]) {
          const title = page.locator(heading).locator(".mantine-Text-root").first();
          const lines = await title.evaluate(
            (el) => el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight)
          );
          expect(lines, heading).toBeGreaterThanOrEqual(1.5);
        }
    }
  );
}

disclosure("test_nested_child_releases_behind_parent[mobile]", { nested: true }, async (page) => {
  await expect(page.locator(outer)).toHaveAttribute("data-expanded", "true");
  await scrollTo(page, "following-nested", (await box(page, outer)).height + 16);
  await at(page, outer, 0);
  const parent = await box(page, outer);
  const child = await box(page, inner);
  expect(child.y + child.height).toBeLessThanOrEqual(parent.y + parent.height + 1);
  const z = (selector: string) => page.locator(selector).evaluate((el) => Number(getComputedStyle(el).zIndex));
  expect(await z(outer)).toBeGreaterThan(await z(inner));
});

disclosure("test_nested_parent_releases_after_content[mobile]", { nested: true }, async (page) => {
  await scrollTo(page, "following-outer", 64);
  await released(page, inner);
  await released(page, outer);
});

const tool = { nested: true, toolOutput: true };
async function stack(page: Page, target: string, padding: number) {
  const height = (await box(page, outer)).height;
  const slot = height + (await box(page, inner)).height;
  await scrollTo(page, target, slot + padding);
  await at(page, outer, 0);
  await at(page, inner, height);
  return slot;
}

disclosure("test_output_heading_stacks_below_tool[mobile]", { ...tool, afterOutput: false }, async (page) => {
  const slot = await stack(page, "output-paragraph", (await box(page, output)).height + 16);
  await at(page, output, slot);
  const edges = [];
  for (const selector of [outer, inner, output]) {
    const bounds = await box(page, selector + " .mantine-Accordion-chevron");
    edges.push(bounds.x + bounds.width);
  }
  expect(Math.max(...edges) - Math.min(...edges)).toBeLessThanOrEqual(1);
});

disclosure("test_output_heading_enters_below_tool[mobile]", tool, async (page) => {
  const slot = await stack(page, "before-output", 16);
  const y = await top(page, output);
  expect(y).toBeGreaterThan(slot + 4);
  expect(y).toBeLessThan((await box(page, scroll)).height);
});

disclosure(
  "test_collapsed_output_keeps_its_sticky_slot[mobile]",
  { ...tool, outputOpen: false, beforeOutput: false },
  async (page) => {
    const slot = await stack(page, output, 0);
    await at(page, output, slot);
    await expect(page.locator(output)).toHaveAttribute("data-expanded", "false");
  }
);

disclosure("test_output_heading_releases_after_content[mobile]", tool, async (page) => {
  await stack(page, "following-output", 16);
  await released(page, output);
});
