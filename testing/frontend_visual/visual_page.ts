/// <reference types="node" />
import * as fs from "node:fs";
import { dirname, join } from "node:path";
import { monitorEventLoopDelay, type ELDHistogram } from "node:perf_hooks";
import { pathToFileURL } from "node:url";
import { chromium, type Locator, type Page } from "playwright";
import { publishFile } from "../../devinfra/testing/output_writer";

import { afterAll, it } from "vitest";
import { expect } from "playwright/test";

interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

declare global {
  interface Window {
    __visualNetworkLedger__?: { pending: string[]; violations: string[] };
    __visualMainThreadLag__?: { longestMs: number; endedAt: string | null };
    captureDiagnostics(
      targets?: [Element],
      extra?: Rect | null
    ): { clip: Rect | null; diagnostics: Record<string, unknown> };
  }
}

export interface Viewport {
  width: number;
  height: number;
  scale: number;
  hasTouch?: boolean;
  colorScheme?: "light" | "dark";
}
export const desktop: Viewport = { width: 1200, height: 900, scale: 1 };
export const mobile: Viewport = { width: 412, height: 915, scale: 2.625 };

export type Capture = (options?: {
  checkpoint?: string;
  label?: string;
  target?: Locator;
  include?: Locator;
  clearHover?: boolean;
}) => Promise<Buffer>;
export type Diagnostics = (checkpoint: string, data: unknown) => void;
type VisualBody = (page: Page, capture: Capture, viewport: Viewport, diagnostics: Diagnostics) => Promise<void>;

// Bazel shards a spec by case. Keep registration order deterministic so every
// desktop and phone case runs on exactly one worker.
let ordinal = 0;
function register(id: string, viewport: Viewport, body: VisualBody): void {
  const count = Number(process.env.TEST_TOTAL_SHARDS ?? 1);
  if (count > 1) {
    if (ordinal === 0) fs.writeFileSync(env("TEST_SHARD_STATUS_FILE"), "");
    if (ordinal++ % count !== Number(env("TEST_SHARD_INDEX"))) return;
  }
  it(id, () => runVisualCase(id, viewport, body));
}

export function visual(name: string, screens: Viewport | "both" | "touch", body: VisualBody): void {
  if (typeof screens !== "string") {
    register(name, screens, body);
    return;
  }
  for (const [label, viewport] of [
    ["desktop", desktop],
    ["mobile", { ...mobile, hasTouch: screens === "touch" }],
  ] as const) {
    const id = name + "[" + label + "]";
    register(id, viewport, body);
  }
}

function env(key: string): string {
  const value = process.env[key];
  if (!value) throw new Error("Missing " + key);
  return value;
}

export function appMount(mount: (route: string) => void): (page: Page, route: string) => Promise<void> {
  return async (page: Page, route: string) => {
    await page.evaluate(mount, route);
    await expect(page.locator("#app > *").first()).toBeAttached();
  };
}

export async function inViewport(target: Locator): Promise<void> {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}

export async function scrollIntoView(target: Locator): Promise<void> {
  await target.evaluate((element) => element.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(target.page());
  await inViewport(target);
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
    // Match page_capture.py: require three quiet frames from harnesses with a fetch ledger.
    const ledger = window.__visualNetworkLedger__;
    if (ledger) {
      const deadline = performance.now() + 10000;
      for (let quiet = 0; quiet < 3;) {
        await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
        if (ledger.violations.length) throw new Error(ledger.violations.join("\n"));
        if (performance.now() > deadline) throw new Error("Requests still pending: " + ledger.pending.join(", "));
        quiet = ledger.pending.length ? 0 : quiet + 1;
      }
    }
  });
}

// Chromium loads font preferences from the profile and fixes device scale at launch.
// Keep the profile's default tab unused. Each case gets its own isolated storage.
const workers = new Map<number, ReturnType<typeof launch>>();
afterAll(async () => {
  for (const worker of workers.values()) await (await worker).browser.close();
  workers.clear();
});

async function launch(scale: number) {
  const root = env("TEST_SRCDIR");
  const workspace = join(root, env("TEST_WORKSPACE"));
  const assets = join(workspace, "testing/frontend_visual/assets");
  const profile = fs.mkdtempSync(join(env("TEST_TMPDIR"), "profile-"));
  fs.mkdirSync(join(profile, "Default"));
  fs.copyFileSync(join(assets, "chromium_font_preferences.json"), join(profile, "Default/Preferences"));
  const flags = JSON.parse(fs.readFileSync(join(workspace, "testing/browser/chromium-flags.json"), "utf8")) as {
    containerBase: string[];
    deterministicExtra: string[];
  };
  const context = await chromium.launchPersistentContext(profile, {
    executablePath: join(root, env("CHROME")),
    env: {
      ...process.env,
      FONTCONFIG_FILE: join(workspace, "testing/frontend_visual/fonts/fonts.conf"),
      XDG_CACHE_HOME: profile,
    },
    args: [
      ...flags.containerBase,
      ...flags.deterministicExtra,
      "--allow-file-access-from-files",
      "--force-device-scale-factor=" + scale,
    ],
  });
  const browser = context.browser();
  if (!browser) throw new Error("Chromium did not expose the profile browser");
  return { browser, assets, root };
}

/** The harness page, or a file beside it, that `url` names on the page's own origin. */
function harnessFile(harness: string, pageUrl: string, url: string): string | null {
  const page = new URL(pageUrl);
  const { origin, pathname } = new URL(url);
  const directory = page.pathname.slice(0, page.pathname.lastIndexOf("/") + 1);
  if (origin !== page.origin || !pathname.startsWith(directory)) return null;
  if (pathname === page.pathname) return harness;
  const file = join(dirname(harness), pathname.slice(directory.length));
  return fs.existsSync(file) ? file : null;
}

const PRESSURE = ["cpu", "io", "memory"] as const;
const CPU_FIELDS = ["user", "nice", "system", "idle", "iowait", "irq", "softirq", "steal"] as const;
// /proc counts CPU time in USER_HZ, which Linux fixes at 100 for user space.
const seconds = (ticks: number) => ticks / 100;

interface MachineSample {
  at: number;
  cpu: number[];
  pressure: Record<(typeof PRESSURE)[number], number | null>;
  processes: Map<string, Process>;
}

// `type` is Chromium's --type argument, which names a browser child such as a renderer. The children rewrite
// their command line with spaces between arguments.
interface Process {
  comm: string;
  type: string | null;
  ticks: number;
}

/** CPU time and pressure on the test's machine, to tell a stalled machine from a stalled page or runner. */
function sampleMachine(): MachineSample {
  const pressure = (kind: string): number | null => {
    const path = `/proc/pressure/${kind}`;
    // Kernels built without PSI have no /proc/pressure.
    if (!fs.existsSync(path)) return null;
    return Number(/^some .* total=(\d+)$/m.exec(fs.readFileSync(path, "utf8"))![1]);
  };
  const processes = new Map<string, Process>();
  for (const pid of fs.readdirSync("/proc").filter((name) => /^\d+$/.test(name))) {
    let stat: string;
    let cmdline: string;
    try {
      stat = fs.readFileSync(`/proc/${pid}/stat`, "utf8");
      cmdline = fs.readFileSync(`/proc/${pid}/cmdline`, "utf8");
    } catch (error) {
      const { code } = error as NodeJS.ErrnoException;
      // The process exited after the listing.
      if (code === "ENOENT" || code === "ESRCH") continue;
      throw error;
    }
    const close = stat.lastIndexOf(")");
    // Fields from the third (state) on; utime and stime are the 14th and 15th.
    const fields = stat.slice(close + 2).split(" ");
    processes.set(pid, {
      comm: stat.slice(stat.indexOf("(") + 1, close),
      type: /[\0 ]--type=([^\0 ]+)/.exec(cmdline)?.[1] ?? null,
      ticks: Number(fields[11]) + Number(fields[12]),
    });
  }
  return {
    at: performance.now(),
    cpu: fs.readFileSync("/proc/stat", "utf8").split("\n")[0]!.trim().split(/\s+/).slice(1).map(Number),
    pressure: { cpu: pressure("cpu"), io: pressure("io"), memory: pressure("memory") },
    processes,
  };
}

/** What a failed case's machine, runner and page did since the case started. */
async function failureReport(page: Page, loop: ELDHistogram, start: MachineSample) {
  const end = sampleMachine();
  // A stalled page may not answer; the report must not wait on it.
  const pageLag = await Promise.race([
    page.evaluate(() => window.__visualMainThreadLag__ ?? null).catch((error: unknown) => String(error)),
    new Promise<string>((resolve) => setTimeout(() => resolve("no answer within 5 s"), 5000).unref()),
  ]);
  return {
    elapsed_s: (end.at - start.at) / 1000,
    page_main_thread: pageLag,
    runner_event_loop: { max_ms: loop.max / 1e6, p99_ms: loop.percentile(99) / 1e6 },
    machine_cpu_s: Object.fromEntries(CPU_FIELDS.map((field, i) => [field, seconds(end.cpu[i]! - start.cpu[i]!)])),
    machine_pressure_some_ms: Object.fromEntries(
      PRESSURE.map((kind) => {
        const [before, after] = [start.pressure[kind], end.pressure[kind]];
        return [kind, before === null || after === null ? null : (after - before) / 1000];
      })
    ),
    busiest_processes: [...end.processes]
      .map(([pid, { comm, type, ticks }]) => ({
        pid,
        comm,
        type,
        cpu_s: seconds(ticks - (start.processes.get(pid)?.ticks ?? 0)),
      }))
      .filter((process) => process.cpu_s > 0)
      .sort((a, b) => b.cpu_s - a.cpu_s)
      .slice(0, 8),
  };
}

/** Where to capture `clip`, in document coordinates: inside the viewport if it fits, so Playwright doesn't resize it.
 *
 * `fullPage` on a page taller than the viewport has Chromium grow the viewport for the capture. That rasters sticky
 * and other composited layers again after the repaint above, a device pixel off in some runs. A target scrolled to an
 * edge can overhang by a fraction of a pixel, which the capture drops.
 */
async function screenshotArea(page: Page, clip: Rect | null): Promise<{ clip?: Rect; fullPage: boolean }> {
  if (!clip) return { fullPage: false };
  const view = await page.evaluate(() => ({ x: scrollX, y: scrollY, width: innerWidth, height: innerHeight }));
  const x = clip.x - view.x;
  const y = clip.y - view.y;
  const inside = x > -1 && y > -1 && x + clip.width < view.width + 1 && y + clip.height < view.height + 1;
  return inside ? { clip: { ...clip, x, y }, fullPage: false } : { clip, fullPage: true };
}

export async function runVisualCase(caseId: string, viewport: Viewport, body: VisualBody): Promise<void> {
  const publish = (role: "screenshot" | "trace" | "diagnostics", source: string, checkpoint?: string, label?: string) =>
    publishFile(env("TEST_UNDECLARED_OUTPUTS_DIR"), {
      caseId,
      role,
      source,
      checkpoint,
      label: label ?? checkpoint ?? caseId,
      title: env("VISUAL_TITLE"),
    });
  const { width, height, scale, hasTouch } = viewport;
  let worker = workers.get(scale);
  if (!worker) {
    worker = launch(scale);
    workers.set(scale, worker);
  }
  const { browser, assets, root } = await worker;
  const output = fs.mkdtempSync(join(env("TEST_TMPDIR"), "case-"));
  function diagnostics(checkpoint: string | undefined, data: unknown): void {
    const path = join(output, "diagnostics.json");
    fs.writeFileSync(path, JSON.stringify(data));
    publish("diagnostics", path, checkpoint);
  }
  const context = await browser.newContext({
    viewport: { width, height },
    deviceScaleFactor: scale,
    hasTouch,
    colorScheme: viewport.colorScheme,
    locale: "en-US",
    timezoneId: "UTC",
    reducedMotion: "reduce",
  });
  const start = sampleMachine();
  const loop = monitorEventLoopDelay({ resolution: 20 });
  loop.enable();
  try {
    const asset = (name: string) => fs.readFileSync(join(assets, name), "utf8");
    await context.addInitScript(`(() => { ${asset("frozen_clock.js")} frozenClock(1738411200000);
${asset("main_thread_lag.js")} mainThreadLag();
window.captureDiagnostics = ${asset("capture_diagnostics.js")} })()`);
    // Pages show some UUIDs they mint. Count in session storage, so a reloaded page mints new ones.
    await context.addInitScript(() => {
      crypto.randomUUID = () => {
        const next = Number(sessionStorage.getItem("visual-uuid-count") ?? "0") + 1;
        sessionStorage.setItem("visual-uuid-count", String(next));
        // The composer names its drafts by a UUID without its last digits, so those can't hold the count.
        return `${next.toString(16).padStart(8, "0")}-0000-4000-8000-000000000000`;
      };
    });
    const page = await context.newPage();
    const errors: Error[] = [];
    page.on("pageerror", (e) => errors.push(e));
    page.setDefaultTimeout(15000);
    const harness = join(root, env("HARNESS_PATH"));
    const pageUrl = process.env.PAGE_URL;
    await page.route("**/*", (route) => {
      const url = route.request().url();
      if (url.startsWith("file:")) return route.continue();
      const file = pageUrl && harnessFile(harness, pageUrl, url);
      if (file) return route.fulfill({ path: file });
      errors.push(new Error("Unexpected request: " + url));
      return route.abort();
    });
    const trace =
      process.env.VISUAL_TRACE !== "0" &&
      (!process.env.VISUAL_TRACE_CAPTURE_NAME || process.env.VISUAL_TRACE_CAPTURE_NAME === caseId);
    if (trace) await context.tracing.start({ screenshots: true, snapshots: true, title: caseId });
    try {
      await page.goto(pageUrl ?? pathToFileURL(harness).href);
      await body(
        page,
        async ({ checkpoint, label, target, include, clearHover } = {}) => {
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
          const path = join(output, "capture.png");
          const extra = await include?.boundingBox();
          if (include && !extra) throw new Error("Missing capture bounds for " + include.toString());
          const sample = target
            ? await target.evaluate((element, extra) => window.captureDiagnostics([element], extra), extra)
            : await page.evaluate(() => window.captureDiagnostics());
          const png = await page.screenshot({ path, ...(await screenshotArea(page, sample.clip)) });
          diagnostics(checkpoint, {
            case_id: caseId,
            checkpoint: checkpoint ?? null,
            sample: "before_screenshot",
            scale: "device",
            full_page: false,
            ...sample.diagnostics,
          });
          publish("screenshot", path, checkpoint, label);
          return png;
        },
        viewport,
        diagnostics
      );
      // Tests may skip capture or trigger a handled fetch failure after their last screenshot.
      await waitForStable(page);
      expect(errors).toEqual([]);
    } catch (error) {
      diagnostics("failure", {
        case_id: caseId,
        checkpoint: "failure",
        sample: "failure",
        ...(await failureReport(page, loop, start)),
      });
      throw error;
    } finally {
      if (trace) {
        const path = join(output, "trace.zip");
        await context.tracing.stop({ path });
        publish("trace", path);
      }
    }
  } finally {
    loop.disable();
    await context.close();
  }
}
