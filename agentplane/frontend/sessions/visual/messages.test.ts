import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type { mountMessage } from "./messages_entry";

vi.setConfig({ testTimeout: 30000 });
declare global {
  interface Window {
    mountMessage: typeof mountMessage;
  }
}

async function mount(page: Page, props: Parameters<typeof mountMessage>[0]) {
  await page.evaluate((props) => window.mountMessage(props), props);
  return page.getByTestId("history-row-frame");
}
async function box(el: Locator) {
  const bounds = await el.boundingBox();
  if (!bounds) throw new Error("Missing bounds for " + el.toString());
  return bounds;
}
async function evidence(page: Page, author: "user" | "assistant") {
  const text = author === "user" ? "List the repository files." : "Next I will read the focused implementation.";
  const frame = await mount(page, { author, text });
  const row = page.getByTestId("history-row");
  await expect(row).toContainText(text);
  const owner = row.locator(author === "user" ? ".transcript-user-bubble" : ".transcript-inspection-owner");
  const button = row.locator("button.transcript-inspection-toggle");
  await expect(button).toHaveAccessibleName("Evidence");
  await waitForStable(page);
  return { frame, row, owner, button };
}

for (const author of ["user", "assistant"] as const) {
  visual(`test_evidence_button_reveals_on_hover[${author}]`, desktop, async (page, capture) => {
    const { owner, button, frame } = await evidence(page, author);
    await owner.hover();
    await expect(button).toHaveCSS("opacity", "1");
    await capture({ target: frame });
  });
}
visual("test_evidence_button_reveals_on_tap[mobile-touch]", { ...mobile, hasTouch: true }, async (page, capture) => {
  const { owner, button, frame } = await evidence(page, "assistant");
  await owner.tap();
  await expect(owner).toHaveAttribute("data-inspection-revealed", "");
  await expect(button).toHaveCSS("opacity", "1");
  await expect(button).toHaveAttribute("aria-expanded", "false");
  await capture({ target: frame });
});

function markdown(page: Page, text: string) {
  return mount(page, { author: "assistant", streaming: false, text });
}
function fence(code: string, lang = "mermaid") {
  return "```" + lang + "\n" + code + "\n```\n";
}
async function diagrams(page: Page, text: string) {
  const frame = await markdown(page, text);
  const images = page.locator(".ui-mermaid img");
  await expect(images).toHaveCount(2);
  await expect(images.first()).toBeVisible();
  await expect(images.last()).toBeVisible();
  await page.waitForFunction(() =>
    Array.from(document.querySelectorAll<HTMLImageElement>(".ui-mermaid img")).every(
      (img) => img.complete && img.naturalWidth > 0
    )
  );
  const toggles = page.locator(".ui-mermaid-expand");
  await expect(toggles).toHaveCount(2);
  return { frame, images, toggles };
}
async function svg(image: Locator) {
  return image.evaluate((img) => {
    const data = decodeURIComponent((img as HTMLImageElement).src.split(",").slice(1).join(","));
    const document = new DOMParser().parseFromString(data, "image/svg+xml");
    return {
      label: document.documentElement.textContent,
      unsafe: !!document.querySelector("a, script, foreignObject, image, [onclick]"),
    };
  });
}
for (const colorScheme of ["light", "dark"] as const) {
  for (const [screen, size] of Object.entries({ desktop, mobile })) {
    const viewport = { ...size, colorScheme };
    for (const author of ["user", "assistant"] as const) {
      visual(`test_session_evidence_panel[${author}-${colorScheme}-${screen}]`, viewport, async (page, capture) => {
        const { row, frame, button, owner } = await evidence(page, author);
        await button.focus();
        await button.press("Enter");
        await expect(button).toHaveAttribute("aria-expanded", "true");
        const frames = row.locator("[data-evidence-observation]").first();
        await expect(frames).toBeVisible();
        if (author === "user") {
          await expect(owner.locator(".ui-disclosure")).toHaveCount(0);
          const bubble = await box(owner);
          const panel = await box(row.locator(".ui-disclosure").first());
          const outer = await box(row);
          expect(panel.y).toBeGreaterThanOrEqual(bubble.y + bubble.height);
          expect(Math.abs(panel.x - outer.x)).toBeLessThanOrEqual(1);
          expect(Math.abs(panel.width - outer.width)).toBeLessThanOrEqual(1);
        }
        await button.blur();
        await capture({ target: frame, clearHover: true });
        await frames.getByRole("button", { name: /Observation .* raw frames/ }).click();
        await expect(frames.locator(".ui-code-block")).toBeVisible();
        await capture({ target: frame, checkpoint: "raw_frames", clearHover: true });
      });
    }
    visual(`test_session_mermaid_diagrams[${colorScheme}-${screen}]`, viewport, async (page, capture) => {
      const { frame, images } = await diagrams(
        page,
        "**Dependencies**\n\n" +
          fence(`flowchart LR
    A[Verify rollout] --> B[Inventory consumers]
    B --> C[Remove legacy executor]`) +
          "\n**Attachment lifecycle**\n\n" +
          fence(`stateDiagram-v2
    Attached --> Detaching: Request detachment
    Detaching --> Detached: History sealed
    Detached --> Attached: Restore`)
      );
      expect((await svg(images.first())).label).toContain("Verify rollout");
      expect((await svg(images.last())).label).toContain("Attached");
      await capture({ target: frame });
      await page.locator(".ui-mermaid summary").first().click();
      await expect(page.locator(".ui-mermaid .cm-content").first()).toContainText("flowchart LR");
    });
  }
}

visual("test_session_markdown_code_fence", desktop, async (page, capture) => {
  const signature = "def greet(name: str) -> str:";
  const target = await markdown(
    page,
    "Done. The signature now declares its types explicitly:\n\n" +
      fence(signature + '\n    return f"Hello, {name}!"', "python")
  );
  const code = page.locator(".ui-code-block");
  await expect(code).toBeVisible();
  await expect(code.locator(".cm-content")).toContainText(signature);
  await capture({ target });
});
visual("test_session_mermaid_untrusted_link", desktop, async (page, capture) => {
  const target = await markdown(page, fence('flowchart LR\nA[Start] --> B[Done]\nclick A "javascript:alert(1)"'));
  const image = page.locator(".ui-mermaid img");
  await expect(image).toBeVisible();
  expect((await svg(image)).unsafe).toBe(false);
  await capture({ target });
});
visual("test_session_mermaid_error", desktop, async (page, capture) => {
  const target = await markdown(page, "An invalid diagram:\n\n" + fence("flowchart LR\n  A -->"));
  await expect(page.getByText("Could not render diagram.")).toBeVisible();
  await expect(page.locator(".ui-mermaid .cm-content")).toContainText("flowchart LR");
  await capture({ target });
});

visual("test_session_mermaid_large_diagrams", "both", async (page, capture, viewport) => {
  const stage = (i: number) => `S${i}[Stage ${i} of the release pipeline]`;
  const step = (i: number) => `T${i}[Step ${i}]`;
  const chain = (count: number, node: (i: number) => string) =>
    Array.from({ length: count }, (_, i) => "    " + node(i) + " --> " + node(i + 1)).join("\n");
  const { frame, toggles } = await diagrams(
    page,
    "**Pipeline**\n\n" +
      fence("flowchart LR\n" + chain(3, stage)) +
      "\n**Steps**\n\n" +
      fence("flowchart TB\n" + chain(9, step))
  );
  const sizes = await page.locator(".ui-mermaid-image").evaluateAll((frames) =>
    frames.map((frame) => {
      const image = frame.querySelector("img")!;
      return {
        shown: image.getBoundingClientRect().width,
        natural: Number(image.style.getPropertyValue("--mermaid-width")),
        scrolls: frame.scrollWidth > frame.clientWidth,
      };
    })
  );
  expect(sizes).toHaveLength(2);
  for (const { shown, natural, scrolls } of sizes) {
    expect(shown).toBeGreaterThanOrEqual(natural * 0.6 - 1);
    expect(shown).toBeLessThan(natural);
    if (scrolls) expect(Math.abs(shown - natural * 0.6)).toBeLessThanOrEqual(1);
  }
  await capture({ target: frame, checkpoint: "inline" });
  await toggles.first().click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const full = dialog.locator(".ui-mermaid-fullstage img");
  await expect(full).toBeVisible();
  const layer = await box(dialog);
  expect(layer).toMatchObject({ x: 0, y: 0 });
  expect(Math.abs(layer.width - viewport.width)).toBeLessThanOrEqual(1);
  expect(Math.abs(layer.height - viewport.height)).toBeLessThanOrEqual(1);
  const fitted = await box(full);
  expect(fitted.x).toBeGreaterThanOrEqual(-1);
  expect(fitted.y).toBeGreaterThanOrEqual(-1);
  expect(fitted.x + fitted.width).toBeLessThanOrEqual(viewport.width + 1);
  expect(fitted.y + fitted.height).toBeLessThanOrEqual(viewport.height + 1);
  expect(fitted.width).toBeGreaterThanOrEqual(viewport.width * 0.9);
  await capture({ target: dialog, checkpoint: "full_page" });
  await dialog.getByRole("button", { name: "View diagram fullscreen" }).click();
  await page.waitForFunction(() => document.fullscreenElement !== null);
  await capture({ checkpoint: "full_size" });
  await page.keyboard.press("Escape");
  await page.waitForFunction(() => document.fullscreenElement === null);
  await expect(dialog).toBeVisible();
  const x = fitted.x + fitted.width / 2;
  const y = fitted.y + fitted.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.wheel(0, -120);
  await expect.poll(async () => (await box(full)).width).toBeGreaterThan(fitted.width + 1);
  const before = await box(full);
  await page.mouse.down();
  await page.mouse.move(x - 120, y, { steps: 5 });
  await page.mouse.up();
  expect((await box(full)).x).toBeLessThan(before.x - 50);
  await dialog.getByRole("button", { name: "Close diagram" }).click();
  await expect(dialog).toHaveCount(0);
});
