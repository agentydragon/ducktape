/// <reference types="node" />
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium, type Page } from "playwright-core";
import { expect, it } from "vitest";
import type { HistoryControls } from "./visual_entry";

declare global {
  interface Window {
    historyControls: HistoryControls;
  }
}

const desktop = { width: 1200, height: 900, scale: 1 };
const mobile = { width: 412, height: 915, scale: 2.625 };

function env(key: string): string {
  const value = process.env[key];
  if (!value) throw new Error("Missing " + key);
  return value;
}

async function run({ width, height, scale }: typeof desktop, body: (page: Page) => Promise<void>) {
  const root = env("TEST_SRCDIR");
  const workspace = join(root, env("TEST_WORKSPACE"));
  const assets = join(workspace, "testing/frontend_visual/assets");
  const profile = mkdtempSync(join(env("TEST_TMPDIR"), "profile-"));
  mkdirSync(join(profile, "Default"));
  copyFileSync(join(assets, "chromium_font_preferences.json"), join(profile, "Default/Preferences"));
  const fonts = join(profile, "fonts.conf");
  writeFileSync(
    fonts,
    `<fontconfig><include>/etc/fonts/fonts.conf</include>
    <dir>${dirname(join(root, env("DEJAVU")))}</dir><dir>${join(workspace, "testing/frontend_visual/fonts")}</dir>
    <cachedir>${profile}/font-cache</cachedir></fontconfig>`
  );
  const flags = JSON.parse(readFileSync(join(workspace, "testing/browser/chromium-flags.json"), "utf8")) as {
    containerBase: string[];
    deterministicExtra: string[];
  };
  const context = await chromium.launchPersistentContext(profile, {
    executablePath: join(root, env("CHROME")),
    env: { ...process.env, FONTCONFIG_FILE: fonts },
    args: [
      ...flags.containerBase,
      ...flags.deterministicExtra,
      "--allow-file-access-from-files",
      "--force-device-scale-factor=" + scale,
    ],
    viewport: { width, height },
    deviceScaleFactor: scale,
    locale: "en-US",
    timezoneId: "UTC",
    reducedMotion: "reduce",
  });
  try {
    const clock = readFileSync(join(assets, "frozen_clock.js"), "utf8");
    await context.addInitScript(`(() => { ${clock} frozenClock(1738411200000); })()`);
    const page = await context.newPage();
    const errors: Error[] = [];
    page.on("pageerror", (e) => errors.push(e));
    page.setDefaultTimeout(15000);
    await page.route("**/*", (route) => (route.request().url().startsWith("file:") ? route.continue() : route.abort()));
    await page.goto(pathToFileURL(resolve("testing/visual/index.html")).href);
    await body(page);
    expect(errors).toEqual([]);
  } finally {
    await context.close();
  }
}

async function capture(page: Page, name: string) {
  await page.evaluate(async () => {
    await document.fonts.ready;
  });
  await page.screenshot({ path: join(env("TEST_UNDECLARED_OUTPUTS_DIR"), name + ".png") });
}

it("shows elapsed time while waiting for Session history", async () => {
  await run(mobile, async (page) => {
    const history = await page.evaluateHandle(() => window.historyControls);
    await history.evaluate((h) => {
      h.setState("waiting");
      h.mountRunningSession();
    });
    await page.getByRole("status", { name: "Waiting for Session", exact: true }).waitFor({ state: "attached" });
    await history.evaluate((h) => h.ageOutage(6000));
    await page.getByText(/^Waiting for Session · \d+ s$/).waitFor();
    await capture(page, "waiting-mobile");
  });
}, 30000);

it.each([
  { name: "desktop", viewport: desktop },
  { name: "mobile", viewport: mobile },
])(
  "keeps history visible through reconnect ($name)",
  async ({ name, viewport }) => {
    await run(viewport, async (page) => {
      const history = await page.evaluateHandle(() => window.historyControls);
      await history.evaluate((h) => {
        h.setState("reconnecting");
        h.ageOutage(90000);
        h.mountRunningSession();
      });
      const stale = page.locator('.agentplane-last-seen[data-stale="true"]');
      await stale.getByRole("region", { name: "Session history" }).waitFor();
      await stale.getByText("Last seen").first().waitFor();
      await capture(page, "reconnecting-" + name);
      await history.evaluate((h) => h.setState("live"));
      await stale.first().waitFor({ state: "detached" });
      await page.getByRole("region", { name: "Session history" }).waitFor();
    });
  },
  30000
);
