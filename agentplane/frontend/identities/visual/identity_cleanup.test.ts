import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, visual, desktop } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./identity_cleanup.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.cleanup.mountRoute(route));
async function openIdentity(page: Page, name: string) {
  await mount(page, "/identities/" + name);
  await expect(page.getByRole("tab", { name: "Policy sets" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Delete identity" })).toBeVisible();
}
for (const [name, reference] of [
  ["referenced-identity", "PolicyBinding referenced-identity-operator-grant"],
  ["credential-referenced-identity", "WorkloadCredential agentplane-visual/standing-agent"],
] as const) {
  visual("test_delete_dialog_shows_the_dry_run_refusal" + "[" + name + "]", desktop, async (page, capture) => {
    await openIdentity(page, name);
    await page.getByRole("button", { name: "Delete identity" }).click();
    const dialog = page.getByRole("dialog", { name: `Delete ${name}?` });
    const refusal = dialog.getByRole("alert").filter({ hasText: "The Policy Controller refuses this delete" });
    await expect(refusal.getByRole("list", { name: "References to this identity" })).toHaveText(reference);
    await expect(dialog.getByRole("button", { name: "Delete", exact: true })).toBeDisabled();
    await capture({ target: dialog });
  });
}

visual("test_deleting_an_unreferenced_identity_returns_to_the_list", desktop, async (page) => {
  await openIdentity(page, "unreferenced-identity");
  await page.getByRole("button", { name: "Delete identity" }).click();
  await page
    .getByRole("dialog", { name: "Delete unreferenced-identity?" })
    .getByRole("button", { name: "Delete", exact: true })
    .click();
  const table = page.getByRole("table", { name: "Identities" });
  await expect(table.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
  await expect(table.getByRole("link", { name: "unreferenced-identity", exact: true })).toHaveCount(0);
});

visual("test_identities_referring_bindings_filter", "touch", async (page, capture, viewport) => {
  await mount(page, "/identities");
  const filter = page.getByRole("switch", { name: "Only identities without referring bindings" });
  const help = page.getByRole("button", { name: "About referring bindings" });
  const table = page.getByRole("table", { name: "Identities" });
  await expect(table.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
  await expect(help).toBeVisible();
  await capture({ target: page.locator("#app") });
  if (viewport.hasTouch) await help.tap();
  else await help.focus();
  await expect(page.getByRole("tooltip")).toContainText("Counts bindings the identity does not own");
  await capture({ target: page.locator("#app"), checkpoint: "filter-help" });
  await expect(filter).not.toBeChecked();
  await filter.click();
  await expect(page).toHaveURL(/#\/identities\?unreferenced=1$/);
  await expect(filter).toBeChecked();
  await expect(table.getByRole("link", { name: "referenced-identity", exact: true })).toHaveCount(0);
  await expect(table.getByRole("link", { name: "unreferenced-identity", exact: true })).toBeVisible();
});

async function deleteEnvironment(page: Page, identity?: string, fromList = false) {
  if (identity)
    await page.evaluate((name) => window.cleanup.bindEnvironmentIdentity("suspended-environment", name), identity);
  await mount(page, fromList ? "/environments" : "/environments/suspended-environment");
  await page
    .getByRole("button", { name: fromList ? "More actions for suspended-environment" : "More Environment actions" })
    .click();
  await page.getByRole("menuitem", { name: "Delete" }).click();
  const dialog = page.getByRole("dialog", { name: "Delete suspended-environment?" });
  return {
    dialog,
    checkbox: dialog.getByRole("checkbox", { name: /^Also delete bound Identity/ }),
    confirm: dialog.getByRole("button", { name: "Delete", exact: true }),
  };
}

for (const fromList of [false, true]) {
  visual(
    fromList
      ? "test_environment_list_delete_shows_identity_cleanup"
      : "test_environment_page_delete_offers_independent_identity_cleanup",
    fromList ? desktop : "both",
    async (page, capture) => {
      if (!fromList) await page.evaluate(() => window.cleanup.addAttachedTestVolumes("suspended-environment", 4));
      const { dialog, checkbox } = await deleteEnvironment(page, "unreferenced-identity", fromList);
      await expect(checkbox).toBeEnabled();
      if (!fromList) {
        await expect(checkbox).not.toBeChecked();
        const linkedIdentity = dialog.getByRole("link", { name: "unreferenced-identity" });
        await expect(linkedIdentity).toHaveAttribute("href", "#/identities/unreferenced-identity");
        await expect(dialog.getByRole("link", { name: "workspace volume · 0a60b001" })).toHaveAttribute(
          "href",
          "#/volumes?volume=0a60b001-9d2b-4e6f-8a1c-3b5d7f9e1d26"
        );
        await expect(dialog.getByText("+1 more", { exact: true })).toBeVisible();
      }
      await capture({ target: dialog });
    }
  );
}
visual("test_environment_delete_requires_closed_sessions", "both", async (page, capture) => {
  const sessionId = "11454df8-b8fd-4d4f-b6ee-dbf0e1b25aa5";
  await page.evaluate(
    (sessionId) =>
      window.cleanup.addDispatcherSession({
        sessionId,
        placement: { centralSamplerV1: { executorEnvironmentUid: "0f9c1d2e-0000-4000-8000-00000000e5f6" } },
        status: { admission: "ADMISSION_OPEN" },
        identity: { uid: "identity-referenced-identity" },
      }),
    sessionId
  );
  const { dialog, confirm } = await deleteEnvironment(page);
  await expect(dialog.getByRole("link", { name: "suspended-environment", exact: true })).toHaveAttribute(
    "href",
    "#/environments/suspended-environment"
  );
  await expect(dialog.getByRole("link", { name: "referenced-identity", exact: true })).toHaveAttribute(
    "href",
    "#/identities/referenced-identity"
  );
  // The Session blocks both Environment deletion and Identity cleanup.
  const sessionLinks = dialog.getByRole("link", { name: sessionId.slice(0, 8), exact: true });
  await expect(sessionLinks).toHaveCount(2);
  for (const link of await sessionLinks.all()) await expect(link).toHaveAttribute("href", `#/sessions/${sessionId}`);
  await expect(confirm).toBeDisabled();
  await capture({ target: dialog });
});

visual("test_environment_delete_refuses_referenced_identity_cleanup", desktop, async (page, capture) => {
  const { dialog, checkbox, confirm } = await deleteEnvironment(page, "referenced-identity");
  await expect(checkbox).toBeDisabled();
  await expect(dialog.getByText("PolicyBinding referenced-identity-operator-grant")).toBeVisible();
  await expect(confirm).toBeEnabled();
  await capture({ target: dialog });
});

visual("test_environment_delete_reports_missing_identity", desktop, async (page, capture) => {
  const { dialog } = await deleteEnvironment(page, "removed-identity");
  // A missing Identity has no name to show.
  await expect(dialog.getByRole("checkbox", { name: /^Also delete bound Identity/ })).toBeDisabled();
  await expect(dialog.getByText("The bound Identity incarnation is unavailable.")).toBeVisible();
  await capture({ target: dialog });
});

visual("test_environment_delete_identity_cleanup_waits_for_controller", desktop, async (page, capture) => {
  const { dialog, checkbox, confirm } = await deleteEnvironment(page, "unreferenced-identity");
  await checkbox.check();
  await confirm.click();
  await expect(dialog.getByText("Environment deletion was requested. The identity remains")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Retry identity deletion" })).toBeEnabled();
  await capture({ target: dialog });
});

for (const [route, label, parent] of [
  ["/identities/referenced-identity", "Back to Identities", "/identities"],
  ["/environments/suspended-environment", "Back to Environments", "/environments"],
] as const) {
  visual("test_arrow_only_back_" + parent.slice(1), "both", async (page, capture) => {
    await mount(page, route);
    const back = page.getByRole("button", { name: label, exact: true });
    await expect(back).toBeVisible();
    await expect(back).toHaveText("");
    await capture({ target: page.locator(".agentplane-topbar") });
    await back.click();
    await expect(page).toHaveURL(new RegExp("#" + parent + "$"));
  });
}
