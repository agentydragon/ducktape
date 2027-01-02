import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, scrollIntoView, visual, desktop } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./environment_launch.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.launch.mountRoute(route));
for (const [id, environment, pending, reason] of [
  ["suspended", "suspended-environment", false, "Choose a ready Environment"],
  ["waiting-for-image", "pending-environment", false, "Waiting for the environment-runtime image."],
  ["unconfirmed-create", "ready-environment", true, "Check the earlier attempt"],
] as const) {
  visual(`test_create_session_disabled[${id}]`, "both", async (page, capture) => {
    if (pending)
      await page.evaluate(() => sessionStorage.setItem("agentplane:pending-new-session", "unconfirmed-session"));
    await mount(page, `/environments/${environment}`);
    await page.getByRole("link", { name: "New session", exact: true }).click();
    const form = page.getByRole("region", { name: "New session" });
    const message = form.getByRole("status").filter({ hasText: reason });
    await expect(message).toBeVisible();
    if (id === "waiting-for-image") await expect(message).toContainText("Back-off pulling image");
    const button = form.getByRole("button", { name: "Create session", exact: true });
    await expect(button).toBeDisabled();
    await button.scrollIntoViewIfNeeded();
    await capture({ target: button, include: message });
  });
}

visual("test_environment_create_session_suspended", "both", async (page, capture) => {
  await page.evaluate(() => window.launch.addSuspendedLaunchTargets());
  await mount(page, "/environments/idle-suspended-environment");
  await expect(page.getByText("Creating a session will wake the Environment.", { exact: false })).toBeVisible();
  await page.getByRole("link", { name: "New session", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await capture({ target: page.locator("#app") });
});

visual("test_environment", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment");
  await expect(page.getByRole("table")).toBeVisible();
  await capture({ target: page.locator("#app") });
  await page.getByRole("button", { name: "More Environment actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Environment traces Grafana" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Identity LLM traces Langfuse" })).toBeVisible();
  for (const brandItem of ["Environment traces Grafana", "Identity LLM traces Langfuse"]) {
    const icon = page.getByRole("menuitem", { name: brandItem }).locator("img");
    await icon.evaluate((img: HTMLImageElement) => img.decode());
  }
  await capture({ checkpoint: "environment_trace_menu" });
  await page.getByRole("button", { name: "More Environment actions" }).click();
  const IDLE_SESSION = await page.evaluate(() => window.launch.IDLE_SESSION);
  await page.getByRole("button", { name: `More actions for ${IDLE_SESSION}` }).click();
  await expect(page.getByRole("menuitem", { name: "Session traces Grafana" })).toBeVisible();
  await capture({ checkpoint: "session_trace_menu" });
  await page.getByRole("link", { name: "New session", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await capture({ target: page.locator("#app"), checkpoint: "new_session" });
  const options = page.getByRole("button", { name: "Session options", exact: true });
  const optionsEditor = page.getByRole("textbox", { name: "Options (protobuf JSON)" });
  await expect(options).toHaveAttribute("aria-expanded", "false");
  await options.click();
  await expect(optionsEditor).toHaveValue("{}");
  await optionsEditor.fill("{");
  await expect(page.getByRole("button", { name: "Create session" })).toBeDisabled();
  await scrollIntoView(optionsEditor);
  await capture({ target: page.locator("#app"), checkpoint: "options_validation" });
  await optionsEditor.fill("{}");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await options.click();
  for (const [label, checkpoint] of [
    ["Standing instructions", "standing_instructions"],
    ["Session setup script", "session_setup_script"],
  ] as const) {
    const toggle = page.getByRole("button", { name: label, exact: true });
    await expect(toggle).toBeVisible();
    await toggle.click();
    const textarea = page.getByRole("textbox", { name: label });
    await expect(textarea).toBeVisible();
    await scrollIntoView(textarea);
    await page.mouse.move(0, 0);
    await capture({ target: page.locator("#app"), checkpoint: `${checkpoint}_expanded` });
  }
});

visual("test_central_sampler_launch", "both", async (page, capture) => {
  await page.evaluate(() => window.launch.modelFlags.set("centralSamplerEnabled"));
  await mount(page, "/sessions/new");
  await expect(page.getByRole("combobox", { name: "Harness", exact: true })).toHaveValue("Central sampler");
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("textbox", { name: "Working directory", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Session setup script", exact: true })).toHaveCount(0);
  await capture({ target: page.getByRole("region", { name: "New session" }) });
});
visual("test_route_groups[new]", desktop, async (page, capture) => {
  await page.evaluate(() => window.launch.modelFlags.set("routeGroups"));
  await mount(page, "/environments/ready-environment");
  await page.getByRole("link", { name: "New session", exact: true }).click();
  await page.getByRole("combobox", { name: "Harness", exact: true }).click();
  await page.getByRole("option", { name: "Claude", exact: true }).click();
  const picker = page.getByRole("combobox", { name: "Model", exact: true });
  await expect(picker).toHaveValue("Subscription · Harness Claude Model");
  await picker.click();
  await expect(page.getByText("Subscription", { exact: true })).toBeVisible();
  await expect(page.getByText("API", { exact: true })).toBeVisible();
  await expect(page.getByRole("option")).toHaveCount(2);
  await capture();
  await page.keyboard.press("Escape");
  await expect(picker).toHaveValue("Subscription · Harness Claude Model");
});
