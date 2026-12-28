/// <reference types="node" />
import {
  constants,
  linkSync,
  unlinkSync,
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium, type Locator, type Page } from "playwright-core";
import { createHash } from "node:crypto";

import { expect } from "vitest";

interface Viewport {
  width: number;
  height: number;
  scale: number;
}
export const desktop: Viewport = { width: 1200, height: 900, scale: 1 };
export const mobile: Viewport = { width: 412, height: 915, scale: 2.625 };

function env(key: string): string {
  const value = process.env[key];
  if (!value) throw new Error("Missing " + key);
  return value;
}

// Match the collector protocol in devinfra/pr_visuals/docs/test_output_protocol.md.
function publish(caseId: string, role: "trace" | "screenshot", source: string, checkpoint: string | null = null) {
  const key = createHash("sha256")
    .update(JSON.stringify([caseId, checkpoint, role]))
    .digest("hex");
  const root = join(env("TEST_UNDECLARED_OUTPUTS_DIR"), "test-outputs");
  for (const dir of ["files", "records"]) mkdirSync(join(root, dir), { recursive: true });
  const path = "files/" + key + (role === "trace" ? ".zip" : ".png");
  const record = {
    schema: "ducktape.test-output.v1",
    case_id: caseId,
    checkpoint,
    role,
    path,
    label: checkpoint ?? caseId,
    title: "Agentplane: history",
  };
  copyFileSync(source, join(root, path), constants.COPYFILE_EXCL);
  const temp = join(root, key + ".tmp");
  writeFileSync(temp, JSON.stringify(record), { flag: "wx" });
  linkSync(temp, join(root, "records", key + ".json"));
  unlinkSync(temp);
}

export async function run(
  caseId: string,
  { width, height, scale }: Viewport,
  body: (page: Page, capture: (options?: { checkpoint?: string; target?: Locator }) => Promise<void>) => Promise<void>
): Promise<void> {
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
    await page.route("**/*", (route) => {
      const url = route.request().url();
      if (url.startsWith("file:")) return route.continue();
      errors.push(new Error("Unexpected request: " + url));
      return route.abort();
    });
    const trace =
      process.env.VISUAL_TRACE !== "0" &&
      (!process.env.VISUAL_TRACE_CAPTURE_NAME || process.env.VISUAL_TRACE_CAPTURE_NAME === caseId);
    if (trace) await context.tracing.start({ screenshots: true, snapshots: true, title: caseId });
    try {
      await page.goto(pathToFileURL(resolve("testing/visual/index.html")).href);
      await body(page, async ({ checkpoint, target } = {}) => {
        // Match testing/frontend_visual/page_capture.py: repaint after scrolling so
        // composited layers aren't captured at their previous pixel alignment.
        const session = await context.newCDPSession(page);
        try {
          await session.send("LayerTree.enable");
          await page.evaluate(async () => {
            await document.fonts.ready;
            await Promise.all(
              Array.from(document.images)
                .filter((image) => !image.complete)
                .map((image) => image.decode().catch(() => {}))
            );
            await new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
          });
          await session.send("LayerTree.disable");
        } finally {
          await session.detach();
        }
        expect(errors).toEqual([]);
        const path = join(profile, "capture.png");
        // Match the Python visual harness: clip in document coordinates and round both edges.
        const clip = await target?.evaluate((element) => {
          const box = element.getBoundingClientRect();
          const x = Math.round(box.left + window.scrollX);
          const y = Math.round(box.top + window.scrollY);
          return {
            x,
            y,
            width: Math.round(box.right + window.scrollX) - x,
            height: Math.round(box.bottom + window.scrollY) - y,
          };
        });
        await page.screenshot({ path, clip, fullPage: clip !== undefined });
        publish(caseId, "screenshot", path, checkpoint);
      });
      expect(errors).toEqual([]);
    } finally {
      if (trace) {
        const path = join(profile, "trace.zip");
        await context.tracing.stop({ path });
        publish(caseId, "trace", path);
      }
    }
  } finally {
    await context.close();
  }
}
