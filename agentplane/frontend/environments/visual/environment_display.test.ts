import type {} from "./environment_display.fixture";
import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, visual } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 30000 });
async function status(page: Page, name: string, preset?: string) {
  await page.evaluate(([name, preset]) => window.display.mountEnvironmentStatus(name, preset), [name, preset] as const);
  const diagnostics = page.getByRole("region", { name: "Runtime diagnostics" });
  await expect(diagnostics).toBeAttached();
  return diagnostics;
}
visual("test_starting_environment_status_hover", "both", async (page, capture, { height }) => {
  await page.evaluate(() => window.display.mountEnvironmentStatusTrigger("pending-environment"));
  const target = page.getByRole("button", { name: "Environment status: Starting" });
  await target.hover();
  const include = page.getByRole("dialog", { name: "Environment status" });
  await expect(include).toContainText("Waiting for the Environment Pod to become ready");
  await expect(include).toBeInViewport({ ratio: 1 });
  await target.click();
  await page.mouse.move(1, height - 1);
  await expect(include).toBeVisible();
  await capture({ target, include });
  await page.mouse.click(1, height - 1);
  await expect(include).toBeHidden();
});
visual("test_environment_status_idle_suspended", "both", async (page, capture) => {
  const include = await status(page, "idle-suspended-environment");
  const minutes = page.getByLabel("Idle suspend minutes for idle-suspended-environment");
  await expect(minutes).toHaveValue("30");
  await expect(include.getByRole("heading", { name: "Runtime diagnostics", level: 2 })).toBeVisible();
  await expect(include).toContainText("Runtime diagnostics are unavailable until it is running.");
  await capture({ target: page.getByRole("table").filter({ has: minutes }), include });
});
visual("test_environment_status_details", "both", async (page, capture) => {
  await status(page, "ready-environment", "test-coder");
  const target = page.getByRole("table").filter({ has: page.getByRole("rowheader", { name: "Launch preset" }) });
  await expect(target.getByText("test-coder", { exact: true })).toBeVisible();
  await expect(target.getByRole("rowheader", { name: "Wake on message" })).toBeVisible();
  await expect(page.getByText("Loading Runtime diagnostics…")).toHaveCount(0);
  await capture({ target });
});
for (const colorScheme of ["light", "dark"] as const) {
  visual(
    `test_environment_status_headlamp_links[${colorScheme}]`,
    { ...desktop, colorScheme },
    async (page, capture) => {
      await status(page, "ready-environment");
      const target = page.getByRole("row").filter({ has: page.getByRole("rowheader", { name: "Pod", exact: true }) });
      const icons = target
        .getByRole("link")
        .filter({ has: page.locator("img") })
        .locator("img");
      await expect(icons).toHaveCount(2);
      for (const icon of await icons.all()) {
        await icon.evaluate((img: HTMLImageElement) => img.decode());
        expect((await icon.boundingBox())?.width).toBeGreaterThanOrEqual(8);
      }
      const offset = await target.getByRole("link", { name: "harness-node" }).evaluate((link) => {
        function bottom(node: Node) {
          const r = document.createRange();
          r.selectNodeContents(node);
          return r.getBoundingClientRect().bottom;
        }
        return bottom(link.lastChild!) - bottom(link.parentElement!.firstChild!);
      });
      expect(Math.abs(offset)).toBeLessThan(0.5);
      await capture({ target });
    }
  );
}
visual("test_environment_status_unmet_conditions", "both", async (page, capture) => {
  await status(page, "pending-environment");
  const target = page.locator(".mantine-Accordion-root").filter({ hasText: "Environment conditions" });
  await expect(page.getByText("Loading Runtime diagnostics…")).toHaveCount(0);
  for (const cell of [
    target.getByRole("cell", { name: "PodPending", exact: true }),
    target.getByRole("cell", { name: /ImagePullBackOff/ }),
  ]) {
    await cell.scrollIntoViewIfNeeded();
    await expect(cell).toBeInViewport({ ratio: 1 });
  }
  await capture({ target });
});
visual("test_session_form_shows_when_the_environment_has_no_identity", "both", async (page, capture) => {
  await page.evaluate(() => window.display.mountEnvironmentIdentity(null));
  const target = page.getByRole("region", { name: "Environment identity" });
  await expect(target.getByText("No identity is assigned to this environment.")).toBeVisible();
  await capture({ target });
});
visual("test_session_form_reports_a_missing_environment_identity", "both", async (page, capture) => {
  await page.evaluate(() => window.display.mountEnvironmentIdentity("missing-visual-identity"));
  const target = page.getByRole("region", { name: "Environment identity" });
  await expect(
    target
      .getByRole("alert", { name: "Environment identity is missing" })
      .locator('[title="Identity identity-missing-visual-identity no longer exists"]')
  ).toBeVisible();
  await capture({ target });
});
for (const [watch, label] of [
  ["identity", "Identities"],
  ["bindings", "Policy bindings"],
] as const) {
  visual(`test_session_form_waits_for_a_failing_${watch}_watch`, "both", async (page, capture) => {
    await page.evaluate(
      (watch) => window.display.mountEnvironmentIdentity("environment-policy-identity", watch),
      watch
    );
    const target = page.getByRole("region", { name: "Environment identity" });
    await expect(target.getByRole("status", { name: "Waiting for " + label })).toContainText(
      `Waiting for ${label} · 10 s`
    );
    await capture({ target });
  });
}
