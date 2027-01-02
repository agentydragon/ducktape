import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./action_approvals.fixture";

vi.setConfig({ testTimeout: 60000 });

async function thread(page: Page, flag: Parameters<Window["approvals"]["actionFlags"]["set"]>[0], long = false) {
  await page.evaluate(
    ({ flag, long }) => {
      const a = window.approvals;
      a.actionFlags.set(flag);
      if (long) a.longPendingAction();
      a.mountIdleSession();
    },
    { flag, long }
  );
  await expect(page.locator("#app > *").first()).toBeAttached();
}
function toggle(page: Page) {
  return page.getByRole("button", { name: "Toggle navigation" }).click();
}
async function sidebar(page: Page) {
  if (page.viewportSize()!.width < 600) await toggle(page);
  return page.locator(".agentplane-actions-sidebar");
}
async function attention(page: Page) {
  await thread(page, "pendingActionOverflow");
  if (page.viewportSize()!.width === desktop.width) await toggle(page);
  await expect(page.getByRole("navigation")).toBeHidden();
  return page.locator(".agentplane-actions-attention");
}

for (const state of ["collapsed", "expanded"]) {
  visual(`test_actions_attention_strip_over_session[${state}]`, "both", async (page, capture) => {
    const strip = await attention(page);
    for (const name of ["Approve inspect running demo pods", "Approve read the demo config"])
      await expect(strip.getByRole("button", { name })).toBeVisible();
    const hidden = strip.getByText(/^(echo the test repository handle back|restart the test backup service)$/);
    await expect(hidden).toHaveCount(0);
    if (state === "expanded") {
      await strip.getByRole("button", { name: "Show 2 more" }).click();
      await expect(hidden).toHaveCount(2);
      await expect(strip.getByRole("button", { name: "Show fewer" })).toHaveAttribute("aria-expanded", "true");
    }
    await page.mouse.move(0, 0);
    await expect(page.getByLabel("Message")).toBeVisible();
    await capture();
  });
}

visual("test_actions_attention_strip_keeps_expansion_after_decision", "both", async (page, capture) => {
  const strip = await attention(page);
  await strip.getByRole("button", { name: "Show 2 more" }).click();
  await strip.getByRole("link", { name: "View details for echo the test repository handle back" }).click();
  await page.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(page.getByLabel("Message")).toBeVisible();
  await expect(strip.getByRole("button", { name: "Show fewer" })).toHaveAttribute("aria-expanded", "true");
  await expect(strip.getByText("restart the test backup service")).toBeVisible();
  await expect(strip.getByText("echo the test repository handle back")).toHaveCount(0);
  await capture({ clearHover: true });
});

for (const [id, route] of Object.entries({
  landing: "/",
  session: null,
  environments: "/environments",
  environment: "/environments/ready-environment",
  actions: "/actions",
})) {
  for (const open of [false, true]) {
    visual(
      `test_pending_actions_on_every_route[${id}-sidebar_${open ? "open" : "closed"}]`,
      "both",
      async (page, capture, { width }) => {
        if (route === null) await thread(page, "pendingActions");
        else {
          await page.evaluate((route) => {
            window.approvals.actionFlags.set("pendingActions");
            window.approvals.mountApp(route);
          }, route);
          await expect(page.locator("#app > *").first()).toBeAttached();
        }
        const navigation = page.getByRole("navigation");
        if ((await navigation.isVisible()) !== open) await toggle(page);
        await expect(navigation).toBeVisible({ visible: open });
        const section = page.locator(".agentplane-actions-sidebar");
        await expect(page.locator(".agentplane-actions-attention")).toHaveCount(open || id === "actions" ? 0 : 1);
        await expect(section).toHaveCount(id === "actions" ? 0 : 1);
        if (id === "session" && open) {
          await expect(section.locator(".agentplane-actions-sidebar-toggle")).toHaveAttribute("aria-expanded", "true");
          await expect(section.getByText("restart the test backup service")).toBeVisible();
          await expect(page.getByLabel("Message")).toHaveCount(1);
        }
        if (id === "actions") {
          await expect(page.locator(".ui-disclosure-summary").first()).toBeAttached();
          if ((width === desktop.width) === open) {
            for (const name of ["Approve", "Deny"]) {
              const button = page.getByRole("button", { name }).first();
              await expect(button).toBeVisible();
              if (open) expect((await bounds(button)).width).toBeGreaterThanOrEqual(112);
            }
          }
        }
        await capture({ target: page.locator("#app") });
      }
    );
  }
}

async function bounds(target: Locator) {
  const box = await target.boundingBox();
  if (!box) throw new Error("Missing layout box: " + target.toString());
  return box;
}
visual("test_actions_sidebar_resize", desktop, async (page, capture) => {
  await thread(page, "pendingActions");
  const section = page.locator(".agentplane-actions-sidebar");
  await expect(section.locator(".agentplane-actions-sidebar-toggle")).toHaveAttribute("aria-expanded", "true");
  const box = await bounds(section.getByRole("separator", { name: "Resize Actions area" }));
  const initial = await bounds(section);
  const x = box.x + box.width / 2,
    y = box.y + box.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x, y - 96, { steps: 6 });
  await page.mouse.up();
  expect((await bounds(section)).height).toBeGreaterThanOrEqual(initial.height + 90);
  await capture({ target: page.locator("#app") });
});

visual("test_sidebar_separates_pending_action_cards", "both", async (page, capture) => {
  await thread(page, "pendingActions");
  const section = await sidebar(page);
  const cards = section.locator(".agentplane-actions-sidebar-request");
  await expect(cards).toHaveCount(2);
  await expect(cards.nth(0)).toBeVisible();
  await expect(cards.nth(1)).toBeVisible();
  const first = await bounds(cards.nth(0));
  const second = await bounds(cards.nth(1));
  expect(second.y - (first.y + first.height)).toBeGreaterThanOrEqual(4);
  await capture({ target: section, clearHover: true });
});

visual("test_sidebar_compact_pod_approval", "both", async (page, capture) => {
  await thread(page, "compactPodAction");
  const section = await sidebar(page);
  await expect(section.getByText("inspect running demo pods")).toBeVisible();
  await expect(section.locator(".agentplane-actions-sidebar-name")).toContainText("List pods in namespace test-apps");
  await expect(section.getByRole("link", { name: "View details for inspect running demo pods" })).toBeVisible();
  await expect(section.getByText("kubernetes_admin / pods_list_in_namespace", { exact: true })).toHaveCount(0);
  const summary = section.locator(".agentplane-actions-sidebar-collapsed-preview");
  for (const text of ["app=demo", "status.phase=Running", "test-apps"])
    await expect(summary.getByText(text)).toHaveCount(0);
  await expect(section.getByText("test-apps", { exact: true })).toHaveCount(1);
  await expect(section.getByText("Requested by")).toHaveCount(0);
  await expect(section.getByText("Check the exact call before approving.", { exact: true })).toHaveCount(0);
  for (const name of ["Approve inspect running demo pods", "Deny inspect running demo pods"])
    await expect(section.getByRole("button", { name })).toBeVisible();
  await capture({ target: section });
  await section.getByRole("button", { name: "Expand inspect running demo pods" }).click();
  for (const text of ["app=demo", "status.phase=Running"]) await expect(section.getByText(text)).toBeVisible();
});

for (const [screen, size] of [
  ["desktop", desktop],
  ["phone", mobile],
] as const) {
  visual("test_sidebar_long_ssh_preview_is_bounded_" + screen, size, async (page, capture) => {
    await thread(page, "pendingActions", true);
    const section = await sidebar(page);
    await section.getByRole("button", { name: "Expand restart the test backup service" }).click();
    const preview = section.locator(".agentplane-actions-sidebar-preview").last();
    const show = preview.getByRole("button", { name: "Show all 55 lines" });
    await expect(show).toBeVisible();
    await show.click();
    const heading = preview.locator(".agentplane-command-heading");
    await expect(heading).toBeAttached();
    const less = preview.getByRole("button", { name: "Show less Command" });
    await expect(less).toBeVisible();
    await preview.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
    });
    await waitForStable(page);
    expect(await preview.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
    // The heading must scroll away with the text, not cover the last lines.
    const box = await bounds(heading);
    expect(box.y + box.height).toBeLessThanOrEqual((await bounds(preview)).y + 1);
    await expect(less).toBeInViewport();
    await capture({ target: section });
  });
}

visual("test_profiled_action_requires_full_review", "both", async (page, capture) => {
  await thread(page, "profiledAction");
  const section = await sidebar(page);
  await expect(page.locator('.agentplane-actions-sidebar-toggle[aria-expanded="true"]')).toBeAttached();
  await expect(
    section.getByText("Execution profile · action_service. Review full details before deciding.")
  ).toBeVisible();
  await expect(section.getByRole("button", { name: "Approve restart the test backup service" })).toHaveCount(0);
  await capture({ checkpoint: "profiled-action-sidebar", target: section });
  await section.getByRole("link", { name: "View details for restart the test backup service" }).click();
  await expect(
    page.getByText("Selected principal · Agentplane Action Service workload", { exact: true })
  ).toBeVisible();
  await expect(page.getByTestId("action-execution-profile")).toContainText("Execution profile · action_service");
  for (const name of ["Approve", "Deny"]) await expect(page.getByRole("button", { name, exact: true })).toBeEnabled();
  await capture({ checkpoint: "profiled-action-details", target: page.locator("#app") });
  const topbar = page.locator(".agentplane-topbar");
  await expect(topbar.getByRole("heading", { name: "Action details", exact: true })).toBeVisible();
  await expect(topbar.getByRole("button", { name: "Back to the previous page" })).toBeVisible();
  await expect(
    page.locator(".agentplane-shell-main-content").getByRole("heading", { name: "Action details", exact: true })
  ).toHaveCount(0);
  await capture({ checkpoint: "action-details-header", target: topbar, clearHover: true });
});

visual("test_named_operator_action_shows_the_selected_identity", "both", async (page, capture) => {
  await page.evaluate(() => window.approvals.mountNamedOperatorAction());
  const section = await sidebar(page);
  await section.getByRole("link", { name: "View details for Suspend the test backup Environment" }).click();
  const profile = page.getByTestId("action-execution-profile");
  await expect(profile).toContainText("Runs as");
  await expect(profile.getByText("Only a person signed in with this Identity’s login can approve.")).toBeVisible();
  await expect(profile.getByRole("link", { name: "test-backup-operator" })).toBeVisible();
  await expect(profile).toContainText("UID identity-test-backup-operator");
  await expect(page.getByRole("button", { name: "Approve", exact: true })).toBeEnabled();
  await capture({ target: page.locator("#app") });
});

visual("test_compact_and_full_decisions_show_the_same_operator_identity", "both", async (page, capture) => {
  await page.evaluate(() => window.approvals.mountNamedOperatorAction(true));
  const section = await sidebar(page);

  for (const decision of ["Approve", "Deny"]) {
    await expect(section.getByRole("button", { name: `${decision} Read the test backup Environment` })).toBeEnabled();
  }
  const compactPrincipal = section.getByText(/^Runs as/);
  await expect(compactPrincipal.getByRole("link", { name: "test-backup-operator" })).toBeVisible();
  await expect(compactPrincipal).toContainText("UID identity-test-backup-operator");
  await expect(section.getByText("Only a person signed in with this Identity’s login can approve.")).toBeVisible();
  const compactText = await compactPrincipal.innerText();
  await capture({ checkpoint: "compact-operator-principal", target: section });

  await section.getByRole("link", { name: "View details for Read the test backup Environment" }).click();
  const fullPrincipal = page.getByTestId("action-execution-profile").getByText(/^Runs as/);
  await expect(fullPrincipal.getByRole("link", { name: "test-backup-operator" })).toBeVisible();
  await expect(fullPrincipal).toHaveText(compactText);
  await expect(page.getByRole("button", { name: "Approve", exact: true })).toBeEnabled();
  await capture({ checkpoint: "full-operator-principal", target: page.locator("#app") });
});

visual("test_unprofiled_native_decisions_show_the_delegated_identity", "both", async (page, capture) => {
  await thread(page, "unprofiledNativeRead");
  const section = await sidebar(page);
  const locator = /Selected principal · Calling Identity/;
  await expect(section.getByRole("button", { name: "Approve Read the test backup Environment" })).toBeEnabled();
  const compact = section.getByText(locator);
  await expect(compact.getByText("test-maintenance-agent", { exact: true })).toBeVisible();
  const label = await compact.innerText();
  await capture({ checkpoint: "compact-delegated-identity", target: section });

  await section.getByRole("link", { name: "View details for Read the test backup Environment" }).click();
  await expect(page.getByTestId("action-unprofiled-execution-principal")).toHaveText(label);
  await expect(page.getByRole("button", { name: "Approve", exact: true })).toBeEnabled();
  await capture({ checkpoint: "full-delegated-identity", target: page.locator("#app") });
});

visual("test_unrecorded_principal_is_explicit_on_both_decision_surfaces", "both", async (page, capture) => {
  await thread(page, "compactPodAction");
  const section = await sidebar(page);
  const unrecorded = "Execution principal not recorded.";
  const card = section.locator(".agentplane-actions-sidebar-request").filter({
    has: page.getByRole("button", { name: "Approve inspect running demo pods" }),
  });
  await expect(card.getByText(unrecorded)).toBeVisible();
  await capture({ checkpoint: "compact-unrecorded-principal", target: section });

  await card.getByRole("link", { name: "View details for inspect running demo pods" }).click();
  await expect(page.getByTestId("action-unprofiled-execution-principal")).toHaveText(unrecorded);
  await expect(page.getByRole("button", { name: "Approve", exact: true })).toBeEnabled();
  await capture({ checkpoint: "full-unrecorded-principal", target: page.locator("#app") });
});
