/// <reference types="node" />
import * as fs from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium, type Locator, type Page } from "playwright";
import { createHash } from "node:crypto";

import { expect, it } from "vitest";

declare global {
  interface Window {
    captureDiagnostics(targets: [Element]): { clip: { x: number; y: number; width: number; height: number } };
  }
}

interface Viewport {
  width: number;
  height: number;
  scale: number;
  hasTouch?: boolean;
}
export const desktop: Viewport = { width: 1200, height: 900, scale: 1 };
export const mobile: Viewport = { width: 412, height: 915, scale: 2.625 };

type Capture = (options?: { checkpoint?: string; target?: Locator; clearHover?: boolean }) => Promise<void>;
type VisualBody = (page: Page, capture: Capture, viewport: Viewport) => Promise<void>;

export function visual(name: string, screens: Viewport | "both" | "touch", body: VisualBody): void {
  if (typeof screens !== "string") {
    it(name, () => run(name, screens, body));
    return;
  }
  for (const [label, viewport] of [
    ["desktop", desktop],
    ["mobile", { ...mobile, hasTouch: screens === "touch" }],
  ] as const) {
    const id = name + "[" + label + "]";
    it(id, () => run(id, viewport, body));
  }
}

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
  for (const dir of ["files", "records"]) fs.mkdirSync(join(root, dir), { recursive: true });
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
  fs.copyFileSync(source, join(root, path), fs.constants.COPYFILE_EXCL);
  const temp = join(root, key + ".tmp");
  fs.writeFileSync(temp, JSON.stringify(record), { flag: "wx" });
  fs.linkSync(temp, join(root, "records", key + ".json"));
  fs.unlinkSync(temp);
}

export async function waitForStable(page: Page): Promise<void> {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all(
      Array.from(document.images)
        .filter((image) => !image.complete)
        .map((image) => image.decode().catch(() => {}))
    );
    await new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
  });
}

async function run(caseId: string, viewport: Viewport, body: VisualBody): Promise<void> {
  const { width, height, scale, hasTouch } = viewport;
  const root = env("TEST_SRCDIR");
  const workspace = join(root, env("TEST_WORKSPACE"));
  const assets = join(workspace, "testing/frontend_visual/assets");
  const profile = fs.mkdtempSync(join(env("TEST_TMPDIR"), "profile-"));
  fs.mkdirSync(join(profile, "Default"));
  fs.copyFileSync(join(assets, "chromium_font_preferences.json"), join(profile, "Default/Preferences"));
  const fonts = join(profile, "fonts.conf");
  fs.writeFileSync(
    fonts,
    `<fontconfig><include>/etc/fonts/fonts.conf</include>
    <dir>${dirname(join(root, env("DEJAVU")))}</dir><dir>${join(workspace, "testing/frontend_visual/fonts")}</dir>
    <cachedir>${profile}/font-cache</cachedir></fontconfig>`
  );
  const flags = JSON.parse(fs.readFileSync(join(workspace, "testing/browser/chromium-flags.json"), "utf8")) as {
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
    hasTouch,
    locale: "en-US",
    timezoneId: "UTC",
    reducedMotion: "reduce",
  });
  try {
    const asset = (name: string) => fs.readFileSync(join(assets, name), "utf8");
    await context.addInitScript(`(() => { ${asset("frozen_clock.js")} frozenClock(1738411200000);
window.captureDiagnostics = ${asset("capture_diagnostics.js")} })()`);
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
      await body(
        page,
        async ({ checkpoint, target, clearHover } = {}) => {
          if (clearHover) await page.mouse.move(0, 0);
          await waitForStable(page);
          // Match testing/frontend_visual/page_capture.py: repaint after scrolling so
          // composited layers aren't captured at their previous pixel alignment.
          const session = await context.newCDPSession(page);
          try {
            await session.send("LayerTree.enable");
            await waitForStable(page);
            await session.send("LayerTree.disable");
          } finally {
            await session.detach();
          }
          expect(errors).toEqual([]);
          const path = join(profile, "capture.png");
          const clip = await target?.evaluate((element) => window.captureDiagnostics([element]).clip);
          await page.screenshot({ path, clip, fullPage: clip !== undefined });
          publish(caseId, "screenshot", path, checkpoint);
        },
        viewport
      );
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
