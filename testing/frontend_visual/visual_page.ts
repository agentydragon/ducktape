/// <reference types="node" />
import * as fs from "node:fs";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium, type Locator, type Page } from "playwright";
import { publishFile } from "../../devinfra/testing/output_writer";

import { expect, it } from "vitest";

declare global {
  interface Window {
    __visualNetworkLedger__?: { pending: string[]; violations: string[] };
    captureDiagnostics(
      targets: [Element],
      extra?: { x: number; y: number; width: number; height: number } | null
    ): { clip: { x: number; y: number; width: number; height: number } };
  }
}

interface Viewport {
  width: number;
  height: number;
  scale: number;
  hasTouch?: boolean;
  colorScheme?: "light" | "dark";
}
export const desktop: Viewport = { width: 1200, height: 900, scale: 1 };
export const mobile: Viewport = { width: 412, height: 915, scale: 2.625 };

type Capture = (options?: {
  checkpoint?: string;
  target?: Locator;
  include?: Locator;
  clearHover?: boolean;
}) => Promise<void>;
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

export async function waitForStable(page: Page): Promise<void> {
  await page.evaluate(async () => {
    // Match page_capture.py: require three quiet frames from harnesses with a fetch ledger.
    const ledger = window.__visualNetworkLedger__;
    if (ledger) {
      const deadline = performance.now() + 10000;
      for (let quiet = 0; quiet < 3;) {
        if (ledger.violations.length) throw new Error(ledger.violations.join("\n"));
        if (performance.now() > deadline) throw new Error("Requests still pending: " + ledger.pending.join(", "));
        quiet = ledger.pending.length ? 0 : quiet + 1;
        await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
      }
    }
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
  const publish = (role: "screenshot" | "trace", source: string, checkpoint?: string) =>
    publishFile(env("TEST_UNDECLARED_OUTPUTS_DIR"), {
      caseId,
      role,
      source,
      checkpoint,
      label: checkpoint ?? caseId,
      title: env("VISUAL_TITLE"),
    });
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
    colorScheme: viewport.colorScheme,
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
      await page.goto(pathToFileURL(join(root, env("HARNESS_PATH"))).href);
      await body(
        page,
        async ({ checkpoint, target, include, clearHover } = {}) => {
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
          const extra = await include?.boundingBox();
          if (include && !extra) throw new Error("Missing capture bounds for " + include.toString());
          const clip = await target?.evaluate(
            (element, extra) => window.captureDiagnostics([element], extra).clip,
            extra
          );
          await page.screenshot({ path, clip, fullPage: clip !== undefined });
          publish("screenshot", path, checkpoint);
        },
        viewport
      );
      expect(errors).toEqual([]);
    } finally {
      if (trace) {
        const path = join(profile, "trace.zip");
        await context.tracing.stop({ path });
        publish("trace", path);
      }
    }
  } finally {
    await context.close();
  }
}
