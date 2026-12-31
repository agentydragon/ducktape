import type {} from "./approval_compaction.fixture";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";

// Each case captures both cards and paints the side-by-side board in the browser.
vi.setConfig({ testTimeout: 30_000 });

const options = [
  ["read", "A · Compact reads"],
  ["issue", "B · Exact issue changes"],
  ["command", "C · Full command review"],
] as const;

for (const [option, label] of options) {
  visual(option + "_comparison", "both", async (page, capture, viewport) => {
    const phone = viewport.width === mobile.width;
    const width = phone ? viewport.width - 16 : 240;
    const device = phone ? "Phone" : "Desktop";
    await page.evaluate(({ option, width }) => window.mountApprovalCompaction(option, width), { option, width });

    const regions = page.getByRole("region");
    await expect(regions).toHaveCount(option === "command" ? 1 : 2);
    const pairs = [];
    for (const region of await regions.all()) {
      const before = region.locator('[data-card="before"]');
      const after = region.locator('[data-card="after"]');
      await expect(before.getByRole("link", { name: /View details for/ })).toBeVisible();
      await expect(before.getByText("Details shown as recorded data")).toHaveCount(0);
      await expect(after).toBeVisible();
      const approval = before.getByRole("button", { name: /^Approve / });
      const proposedApproval = after.getByRole("button", { name: /^Approve / });
      await expect(proposedApproval).toHaveCount(await approval.count());
      if (await approval.count()) {
        for (const side of [before, after]) {
          await expect(side.getByText("Execution principal not recorded.")).toBeVisible();
        }
      }
      await waitForStable(page);
      pairs.push({
        title: await region.getAttribute("aria-label"),
        before: (await before.screenshot()).toString("base64"),
        after: (await after.screenshot()).toString("base64"),
      });
    }

    // Render both cards at their native viewport first. Give only the photo board enough room for two columns.
    if (phone) await page.setViewportSize({ width: 2 * width + 48, height: viewport.height });
    await page.evaluate(
      ({ pairs, label, device, viewportWidth, width }) => {
        const board = document.createElement("main");
        board.setAttribute("aria-label", label);
        board.style.cssText =
          "width:max-content;margin:8px;padding:12px;background:var(--mantine-color-body);color:var(--mantine-color-text)";
        const heading = document.createElement("h2");
        heading.style.margin = "0";
        heading.textContent = label + " · " + device + " (" + viewportWidth + " px viewport)";
        board.append(heading);
        for (const pair of pairs) {
          const title = document.createElement("h3");
          title.style.margin = "12px 0 4px";
          title.textContent = pair.title;
          const row = document.createElement("div");
          row.style.cssText = "display:grid;gap:12px;grid-template-columns:repeat(2," + width + "px)";
          for (const [caption, png] of [
            ["Before · Current devel", pair.before],
            ["After · Proposed layout", pair.after],
          ]) {
            const column = document.createElement("section");
            const name = document.createElement("strong");
            name.textContent = caption;
            const image = document.createElement("img");
            image.alt = caption + ": " + pair.title;
            image.src = "data:image/png;base64," + png;
            image.style.cssText = "display:block;margin-top:4px;width:100%";
            column.append(name, image);
            row.append(column);
          }
          board.append(title, row);
        }
        document.getElementById("app")!.hidden = true;
        document.body.append(board);
      },
      { pairs, label, device, viewportWidth: viewport.width, width }
    );
    await capture({ target: page.getByRole("main", { name: label }), label: label + " · " + device });
  });
}
