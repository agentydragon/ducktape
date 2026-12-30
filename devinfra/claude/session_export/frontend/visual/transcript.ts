import type { Locator, Page } from "playwright";

export function transcript(page: Page): Locator {
  return page.locator('[aria-label="Session transcript"] .mantine-ScrollArea-viewport');
}

/** Scrolls only the transcript: to `top` pixels below its top edge, or to its middle. */
export async function scrollTranscriptTo(target: Locator, top?: number): Promise<void> {
  await target.evaluate((element, top) => {
    const viewport = element.closest<HTMLElement>(".mantine-ScrollArea-viewport");
    if (!viewport) throw new Error("Transcript viewport is missing");
    const box = element.getBoundingClientRect();
    top ??= Math.max(0, (viewport.clientHeight - box.height) / 2);
    viewport.scrollTop += box.top - viewport.getBoundingClientRect().top - top;
    viewport.dispatchEvent(new Event("scroll"));
  }, top);
}

export async function height(target: Locator): Promise<number> {
  return target.evaluate((element) => element.getBoundingClientRect().height);
}
