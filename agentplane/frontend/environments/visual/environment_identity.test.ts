import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./environment_identity.fixture";

vi.setConfig({ testTimeout: 30000 });

async function identityPanel(page: Page, state: "ready" | "suspended") {
  await page.evaluate(
    (state) => window.identityControls.mountRoute("/environments/" + state + "-environment?tab=status"),
    state
  );
  return page.getByRole("region", { name: "Environment identity" });
}

async function editor(page: Page) {
  const panel = await identityPanel(page, "suspended");
  await expect(panel.getByText("At last check, no retained credential named an Identity.")).toBeVisible();
  const select = panel.getByRole("combobox", { name: "Identity for next start" });
  await expect(select).toBeEnabled();
  return { panel, select, change: panel.getByRole("button", { name: "Change identity" }) };
}

visual("test_running_environment_shows_identity_without_change", "both", async (page, capture) => {
  const panel = await identityPanel(page, "ready");
  await expect(panel.getByText("Credential at last check: environment-policy-identity")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Change identity" })).toHaveCount(0);
  await capture({ target: panel });
});

visual("test_stopped_environment_can_change_identity", "both", async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await capture({ target: panel, checkpoint: "stopped_identity_editor" });
  await select.click();
  await page.getByRole("option", { name: "unreferenced-identity" }).click();
  await expect(panel.getByText("The next identity can read anything earlier agents left")).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_change_warning" });
  await change.click();
  await expect(panel.getByText("Current: unreferenced-identity")).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_changed" });
});

visual("test_running_environment_identity_change_is_refused", desktop, async (page) => {
  await identityPanel(page, "ready");
  const result = await page.evaluate(async () => {
    try {
      await window.identityControls.setEnvironmentIdentity(
        { name: "ready-environment", uid: "0f9c1d2e-0000-4000-8000-00000000a1b2" },
        { name: "unreferenced-identity", uid: "unreferenced-uid" }
      );
    } catch (error) {
      if (error instanceof Error && "code" in error && "rawMessage" in error)
        return { code: error.code, message: error.rawMessage };
      throw error;
    }
    return null;
  });
  expect(result).toEqual({ code: 9, message: "spec.identity changes only while nothing runs" });
});

visual("test_stopped_environment_shows_session_refusal", desktop, async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await select.click();
  await page.getByRole("option", { name: "credential-referenced-identity" }).click();
  await change.click();
  await expect(panel.getByRole("alert").filter({ hasText: "session-001" })).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_session_refusal" });
});

visual("test_stop_state_changes_during_save_keeps_refusal_visible", desktop, async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await select.click();
  await page.getByRole("option", { name: "git-origin-identity" }).click();
  await change.click();
  await expect(select).toHaveCount(0);
  await expect(panel.getByRole("alert").filter({ hasText: "nothing runs" })).toBeVisible();
  await capture({ target: panel, checkpoint: "identity_race_refusal" });
});

const mount = appMount((route) => window.identityControls.mountRoute(route));
async function openIdentity(page: Page, name: string) {
  await mount(page, "/identities/" + name);
  await expect(page.getByRole("tab", { name: "Policy sets" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Delete identity" })).toBeVisible();
}
visual("test_identity_action_policy", "both", async (page, capture) => {
  await openIdentity(page, "environment-policy-identity");
  await page.getByRole("tab", { name: "Actions", exact: true }).click();
  const panel = page.getByRole("tabpanel", { name: "Actions", exact: true });
  const github = panel.locator("[data-action-group=github]");
  await expect(github.getByRole("heading", { name: "github" })).toBeVisible();
  await expect(github.getByText("create_issue", { exact: true })).toBeVisible();
  await capture({ target: panel });
});

visual("test_environment_heading_identity_labels", "both", async (page, capture) => {
  await page.evaluate(() => {
    for (const [environment, identity] of [
      ["ready-environment", "docs"],
      ["pending-environment", "documentation-and-release-automation-service-account"],
      ["suspended-environment", "suspended-environment"],
    ]) {
      window.identityControls.addIdentity(identity);
      window.identityControls.bindEnvironmentIdentity(environment, identity);
    }
  });
  await mount(page, "/");
  await expect(page.getByRole("link", { name: "Identity: docs", exact: true }).last()).toBeVisible();
  await capture();
});

visual("test_two_environments_using_one_identity", "both", async (page, capture) => {
  await page.evaluate(() =>
    window.identityControls.bindEnvironmentIdentity("ready-environment", "referenced-identity")
  );
  await page.evaluate(() =>
    window.identityControls.bindEnvironmentIdentity("suspended-environment", "referenced-identity")
  );
  await openIdentity(page, "referenced-identity");
  const section = page.getByRole("region", { name: "Environments using this identity" });
  for (const name of ["ready-environment", "suspended-environment"]) {
    await expect(section.getByRole("link", { name })).toHaveAttribute("href", `#/environments/${name}`);
  }
  await capture();
});

visual("test_identities_list", "both", async (page, capture) => {
  await mount(page, "/identities");
  const table = page.getByRole("table", { name: "Identities" });
  await expect(table.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
  await expect(table.getByText("agentplane-visual/kube-reader").filter({ visible: true })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_identities_list_last_seen", mobile, async (page, capture) => {
  await page.evaluate(() => window.identityControls.identityFlags.set("identityStreamDropped"));
  await page.evaluate(() => window.identityControls.ageOutage(10000));
  await mount(page, "/identities");
  const table = page.getByRole("table", { name: "Identities" });
  await expect(table.getByText("referenced-identity", { exact: true })).toBeVisible();
  await expect(page.getByText("Last seen 10 s ago")).toBeVisible();
  await expect(table.getByRole("button", { name: "Delete referenced-identity" })).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

for (const name of ["unreferenced-identity", "git-origin-identity", "identity-with-an-expiring-binding"]) {
  visual("test_identity_page" + "[" + name + "]", "both", async (page, capture) => {
    await openIdentity(page, name);
    await capture({ target: page.locator("#app") });
  });
}

visual("test_session_form_shows_the_selected_environment_identity", "both", async (page, capture) => {
  await page.evaluate(() =>
    window.identityControls.bindEnvironmentIdentity("ready-environment", "environment-policy-identity")
  );
  await mount(page, "/environments/ready-environment");
  await page.getByRole("button", { name: "New session", exact: true }).click();
  const form = page.getByRole("group", { name: "New session" });
  const settings = form.getByRole("region", { name: "Session settings" });
  for (const field of ["Harness", "Model", "Reasoning effort"]) {
    await expect(settings.getByRole("combobox", { name: field, exact: true })).toBeVisible();
  }
  const identity = form.getByRole("region", { name: "Environment identity" });
  await expect(identity).toBeVisible();
  await expect(identity.getByText("environment-policy-identity ·")).toBeVisible();
  const sets = identity.getByRole("list", { name: "Effective policy sets" });
  await expect(sets.getByRole("listitem").filter({ hasText: "harness-push" }).locator("time")).toHaveText("3 h");
  await expect(sets.getByRole("listitem").filter({ hasText: "github-public" })).toHaveText("github-public");
  const reviews = sets.getByRole("listitem").filter({ hasText: "harness-reviews" });
  await expect(reviews).toHaveCount(1);
  await expect(reviews).toHaveText("harness-reviews");
  await expect(sets.getByText("pypi", { exact: true })).toHaveCount(0);
  await identity.scrollIntoViewIfNeeded();
  await expect(identity).toBeInViewport({ ratio: 1 });
  await capture({ target: identity });
  const policySet = sets.getByRole("button", { name: "github-public" });
  await settings.getByRole("combobox", { name: "Harness", exact: true }).focus();
  for (let i = 0; i < 32; i++) {
    await page.keyboard.press("Tab");
    if (await policySet.evaluate((el) => el === document.activeElement)) break;
  }
  await expect(policySet).toBeFocused();
  expect(await policySet.evaluate((element) => element.matches(":focus-visible"))).toBe(true);
  const preview = page.getByRole("tooltip");
  await expect(preview).toContainText("api.github.com");
  await expect(preview).toContainText("ready-environment-github-public");
  await expect(preview).toBeInViewport({ ratio: 1 });
  await capture({ target: sets, include: preview, checkpoint: "session-form-policy-set-preview" });
  const directory = form.getByRole("textbox", { name: "Working directory" });
  await directory.fill("/state/draft-workspace");
  await policySet.press("Enter");
  const details = page.getByRole("dialog", { name: "Policy set: github-public" });
  await expect(details).toContainText("api.github.com");
  await expect(details.getByRole("img", { name: "The egress rule resolves" })).toBeVisible();
  await capture({ target: details, checkpoint: "session-form-policy-set-details" });
  await page.keyboard.press("Escape");
  await expect(details).toHaveCount(0);
  await expect(directory).toHaveValue("/state/draft-workspace");
  await policySet.click();
  await details.getByRole("link", { name: "ready-environment-github-public" }).click();
  const bindings = page.getByRole("region", { name: "Bindings for environment-policy-identity" });
  const binding = bindings.getByRole("row").filter({ hasText: "ready-environment-github-public" });
  await expect(binding).toBeFocused();
  await expect(bindings.getByText("ready-environment-push-afternoon", { exact: true })).toBeVisible();
  await expect(bindings.getByRole("button", { name: "Grant policy sets" })).toBeVisible();
  await expect(binding.getByRole("button", { name: "Revoke" })).toHaveAttribute("data-disabled", "true");
  await page.getByRole("tab", { name: "Policy sets" }).click();
  const panel = page.getByRole("tabpanel", { name: "Policy sets" });
  await expect(panel.getByRole("list", { name: "Effective policy sets" })).toBeVisible();
  await panel.scrollIntoViewIfNeeded();
  await capture({ target: panel, checkpoint: "identity_policy_sets" });
});

visual("test_environment_egress_watch", "both", async (page, capture) => {
  await page.evaluate(() => window.identityControls.ageOutage(6000));
  await mount(page, "/environments/ready-environment?tab=egress_log");
  await expect(page.getByText("Requests made as Identity environment-policy-identity", { exact: false })).toBeVisible();
  if (page.viewportSize()!.width < 600) {
    await expect(page.getByRole("status", { name: "Waiting for Egress decisions" })).toBeVisible();
    await expect(page.getByText(/^Waiting for Egress decisions · \d+ s$/)).toBeVisible();
  } else {
    await expect(page.getByText("example.invalid", { exact: false })).toBeVisible();
  }
  await capture({ target: page.locator("#app") });
});

visual("test_launch_with_existing_identity", "both", async (page, capture) => {
  await page.evaluate(() =>
    window.identityControls.bindEnvironmentIdentity("ready-environment", "referenced-identity")
  );
  await mount(page, "/environments?preset=test-coder");
  await page.getByRole("combobox", { name: "Identity name", exact: true }).fill("referenced");
  await page.getByRole("option", { name: "referenced-identity", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Policy sets" })).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Name", exact: true })).toHaveAttribute("placeholder", "test-coder-1");
  await capture({ target: page.locator("#app") });
  const identity = page.getByRole("group", { name: "Identity", exact: true });
  await expect(identity.getByRole("list", { name: "Effective policy sets" }).getByRole("listitem")).toHaveText([
    "pypi",
  ]);
  await identity.scrollIntoViewIfNeeded();
  await capture({ target: identity, checkpoint: "existing_identity_policy_sets" });
});
