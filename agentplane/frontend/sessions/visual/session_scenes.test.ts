import type {} from "./session_scenes.fixture";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "../testing/session_ids";

vi.setConfig({ testTimeout: 90000 });
const mount = appMount((route) => window.sessionScenesVisual.mountSessionScreen(route));
visual("test_session_title_bar_desktop_and_phone", "both", async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  const title = page.locator(".agentplane-page-title-bar");
  await expect(title.getByRole("textbox")).toBeVisible();
  const details = title.locator(".agentplane-page-title-details:visible");
  await expect(details).toHaveText("ready-environment · Claude");
  const environment = title.getByRole("link", { name: "ready-environment" });
  await expect(environment).toHaveAttribute("href", "#/environments/ready-environment");
  await capture({ target: page.locator(".agentplane-topbar") });
  const viewport = page.viewportSize()!;
  if (viewport.width < 600) {
    for (const [width, label] of [
      [340, "ready-environment"],
      [260, "Claude"],
    ] as const) {
      await page.setViewportSize({ ...viewport, width });
      await expect(details).toHaveText(label);
      await expect(environment).toHaveCount(label === "Claude" ? 0 : 1);
      await capture({ target: page.locator(".agentplane-topbar"), checkpoint: label });
    }
    await page.setViewportSize(viewport);
    await expect(details).toHaveText("ready-environment · Claude");
  }
});

visual("test_session_recovery_messages", "both", async (page, capture) => {
  await page.evaluate((value) => window.sessionScenesVisual.recovery(value), "messages" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[aria-label="Retention unknown"]').first()).toBeAttached();
  await capture();
});

visual("test_session_recovery_tools", desktop, async (page, capture) => {
  await page.evaluate((value) => window.sessionScenesVisual.recovery(value), "tools" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[aria-label="Retention unknown"]').first()).toBeAttached();
  await capture();
});

visual("test_session_recovery_quiet", desktop, async (page, capture) => {
  await page.evaluate((value) => window.sessionScenesVisual.recovery(value), "quiet" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="50"]').first()).toBeAttached();
  await capture();
});

visual("test_session_error", desktop, async (page, capture) => {
  await page.evaluate((value) => window.sessionScenesVisual.failedTurn(value), false);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="6"]').first()).toBeAttached();
  await expect(page.locator('.agentplane-session-status-indicator[data-status="turn_error"]').first()).toBeAttached();
  await capture();
});

visual("test_session_error_phone", mobile, async (page, capture) => {
  await page.evaluate((value) => window.sessionScenesVisual.failedTurn(value), true);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="8"]').first()).toBeAttached();
  await expect(page.locator('.agentplane-session-status-indicator[data-status="turn_error"]').first()).toBeAttached();
  await capture();
});

visual("test_session_interleaved", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.interleavedEvents());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="18"]').first()).toBeAttached();
  await capture();
});

visual("test_session_lifecycle_group", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.lifecycleGroup());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="50"]').first()).toBeAttached();
  await capture();
});

visual("test_session_setup", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.sessionSetup());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator(':text("Session setup complete")').first()).toBeAttached();
  await capture();
});

visual("test_route_groups[existing]", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.modelFlags.set("routeGroups"));
  await mount(page, "/sessions/" + IDLE_SESSION);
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

for (const environment of ["suspended-environment", "pending-environment"] as const) {
  visual("test_central_sampler_unavailable_executor" + "[" + environment + "]", "both", async (page, capture) => {
    await page.evaluate(() => window.sessionScenesVisual.modelFlags.set("centralSamplerEnabled"));
    await page.evaluate((args) => window.sessionScenesVisual.centralSamplerOnEnvironment(...args), [
      IDLE_SESSION,
      environment,
    ] as const);
    await mount(page, "/sessions/" + IDLE_SESSION);
    await expect(
      page.getByText("Execution Environment is unavailable. Central sampling controls remain available.")
    ).toBeVisible();
    await expect(page.getByRole("textbox", { name: "Message", exact: true })).toBeEnabled();
    if (page.viewportSize()! && page.viewportSize()!.width < 768) {
      await expect(
        page.getByRole("button", { name: new RegExp("^Model and effort: Harness Codex Model") })
      ).toBeEnabled();
    } else {
      await expect(page.getByRole("combobox", { name: "Model", exact: true })).toBeEnabled();
      await expect(page.getByRole("combobox", { name: "Model", exact: true })).toHaveValue("Harness Codex Model");
    }
    await expect(page.getByRole("button", { name: "Interrupt", exact: true })).toBeEnabled();
    await expect(page.getByRole("button", { name: "Resume Environment", exact: true })).toHaveCount(0);
    await page.getByRole("textbox", { name: "Message", exact: true }).fill("Continue the conversation");
    await expect(page.getByRole("button", { name: "Send", exact: true })).toBeEnabled();
    // The Drafts button is marked until the typed text has synced.
    await expect(page.getByRole("button", { name: "Drafts", exact: true })).toBeVisible();
    await capture();
    await page.getByRole("button", { name: "More", exact: true }).click();
    await expect(page.getByRole("menu").getByText(`Environment: ${environment}`, { exact: true })).toBeVisible();
    const link = page.getByRole("menuitem", { name: "Session LLM traces Langfuse", exact: true });
    await expect(link).toBeVisible();
    const href = await link.getAttribute("href");
    if (!href) throw new Error("Missing href");
    expect(new URL(href, "https://example.test").searchParams.getAll("filter")).toEqual([
      `metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id;=;${IDLE_SESSION}`,
    ]);
    await capture({ checkpoint: "session_trace_menu" });
  });
}

visual("test_session", "both", async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_unnamed", "both", async (page, capture) => {
  await mount(page, "/sessions/" + UNNAMED_STOPPED_SESSION);
  await expect(page.locator('[data-session-anchor="34"]').first()).toBeAttached();
  await capture();
});

visual("test_session_unfinished_reasoning", "both", async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.unfinishedReasoning());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator(".transcript-step-title--streaming").first()).toBeAttached();
  await capture();
});

visual("test_session_states", desktop, async (page, capture) => {
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
  await expect(page.locator('.transcript-user-bubble[data-message-phase="failed"]').first()).toBeAttached();
  await expect(page.locator('.transcript-user-bubble[data-message-phase="noop"]').first()).toBeAttached();
  await expect(page.locator('.agentplane-session-status-indicator[data-status="running"]').first()).toBeAttached();
  await capture();
});

visual("test_session_streaming_interleaved", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.streamingInterleaved());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('.ui-streaming-cursor[aria-label="Streaming"]').first()).toBeAttached();
  await expect(page.locator('[aria-label="Session history"][data-layout-settled="true"]').first()).toBeAttached();
  await capture({ target: page.locator(".agentplane-shell-main-content") });
});

visual("test_session_dormant", "both", async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.dormantSession());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[aria-label="Harness not attached"]').first()).toBeAttached();
  await expect(page.getByRole("textbox", { name: "Message" })).toBeEnabled();
  if (page.viewportSize()! && page.viewportSize()!.width < 768) {
    await expect(page.getByRole("button", { name: new RegExp("^Model and effort:") })).toBeEnabled();
  } else {
    await expect(page.getByRole("combobox", { name: "Model", exact: true })).toBeEnabled();
    await expect(page.getByRole("combobox", { name: "Reasoning effort" })).toBeEnabled();
  }
  await expect(page.getByRole("button", { name: "Resume harness" })).toHaveCount(0);
  await capture();
});

visual("test_session_pending", "both", async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.pendingCommands());
  await page.evaluate(() => window.sessionScenesVisual.rememberPendingInput());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[data-command-id="queued-model"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
  await expect(page.locator('.transcript-user-bubble[data-message-phase="local"]').first()).toBeAttached();
  await capture();
});

visual("test_session_pending_input_echo", "both", async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.pendingInputEcho());
  await page.evaluate(() => window.sessionScenesVisual.rememberInputEcho());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(
    page
      .locator(
        '[data-command-id="locally-retained"] .transcript-verbatim:has-text("This browser already knows the text it sent.")'
      )
      .first()
  ).toBeAttached();
  await expect(
    page
      .locator('[data-command-id="remote-pending"] [role="status"][aria-label="Waiting for Complete revision"]')
      .first()
  ).toBeAttached();
  await capture();
});

for (const [id0, flag, stage, summary, reason] of [
  ["unconfirmed", "commandAdmissionTimedOut", "unconfirmed", "Dispatcher receipt unconfirmed", "deadline exceeded"],
  ["refused", "commandSubmissionRefused", "refused", "Submission refused", "Permission denied by Dispatcher"],
] as const) {
  visual("test_session_pending_failed" + "[" + id0 + "]", "both", async (page, capture) => {
    await page.evaluate((value) => window.sessionScenesVisual.commandFlags.set(value), flag);
    await page.evaluate(() => window.sessionScenesVisual.pendingCommands());
    await page.evaluate(() => window.sessionScenesVisual.rememberPendingInput());
    await mount(page, "/sessions/" + RUNNING_SESSION);
    const outcome = page.locator(`[data-stage="${stage}"]`);
    await expect(outcome).toHaveText(summary);
    await expect(outcome).toHaveRole(stage === "refused" ? "alert" : "status");
    const lights = outcome.locator(".agentplane-command-light");
    await expect(lights).toHaveCount(4);
    await expect(lights.nth(0)).toHaveAttribute("data-state", stage === "refused" ? "failed" : "uncertain");
    for (const index of Array.from({ length: 4 - 1 }, (_, index) => index + 1)) {
      await expect(lights.nth(index)).toHaveAttribute("data-state", "future");
    }
    await outcome.getByRole("button", { name: `${summary} · delivery details` }).click();
    const details = page.getByRole("dialog", { name: "Delivery details" });
    await expect(details).toContainText(reason);
    await page.keyboard.press("Escape");
    await expect(details).toHaveCount(0);
    await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
    await expect(page.locator('.transcript-user-bubble[data-message-phase="local"]').first()).toBeAttached();
    await page.locator(".transcript-user-message-aside").getByRole("button", { name: "Retry" }).waitFor();
    await outcome.scrollIntoViewIfNeeded();
    await expect(outcome).toBeInViewport({ ratio: 1 });
    await capture();
  });
}

visual("test_session_pending_controls", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.pendingCommands());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
  const model = page.locator('[data-command-id="queued-model"]');
  const interrupt = page.locator('[data-command-id="queued-interrupt"]');
  await expect(model).toBeInViewport({ ratio: 1 });
  await expect(interrupt).toBeInViewport({ ratio: 1 });
  await capture({
    target: model.locator(".transcript-user-message-aside"),
    include: interrupt.locator(".transcript-user-bubble"),
  });
});

visual("test_session_command_outcomes_phone", mobile, async (page, capture) => {
  await page.evaluate(() => window.sessionScenesVisual.commandOutcomes());
  await page.evaluate(() => window.sessionScenesVisual.rememberSettledCommands());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[data-command-id="queued-model"]').first()).toBeAttached();
  await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
  await expect(page.locator('.transcript-user-bubble[data-message-phase="failed"]').first()).toBeAttached();
  await expect(page.locator('.transcript-user-bubble[data-message-phase="noop"]').first()).toBeAttached();
  await capture();
});

visual("test_session_states_phone", mobile, async (page, capture) => {
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator('[data-session-anchor="16"]').first()).toBeAttached();
  await capture();
});
