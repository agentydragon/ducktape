/// <reference types="node" />
import { mkdtempSync, readdirSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktop, runVisualCase } from "./visual_page";

let output: string;
beforeEach(() => {
  // Keep the test's synthetic captures out of PR review.
  output = mkdtempSync(join(process.env.TEST_TMPDIR ?? tmpdir(), "runner-"));
  vi.stubEnv("TEST_UNDECLARED_OUTPUTS_DIR", output);
  vi.stubEnv("VISUAL_TRACE", "0");
});
afterEach(() => {
  vi.unstubAllEnvs();
});

it("draws canvas text in the pinned generic fonts", async () => {
  await runVisualCase("canvas-fonts", desktop, async (page) => {
    // Canvas text skips the profile's font preferences, which cover only CSS.
    const widths = await page.evaluate(() => {
      const context = document.createElement("canvas").getContext("2d")!;
      const width = (family: string) => {
        context.font = "20px " + family;
        return context.measureText("illustration WWW").width;
      };
      return ["serif", "sans-serif", "monospace", "system-ui"].map((generic, index) => [
        width(generic),
        width(["Liberation Serif", "Liberation Sans", "Liberation Mono", "Liberation Sans"][index]!),
      ]);
    });
    for (const [generic, pinned] of widths) expect(generic).toBe(pinned);
  });
}, 30000);

it("serves the harness from the page's own origin and refuses other requests", async () => {
  vi.stubEnv("PAGE_URL", "https://visual.test/app/");
  await runVisualCase("origin", desktop, async (page) => {
    expect(page.url()).toBe("https://visual.test/app/");
    await page.getByRole("button", { name: "Capture me" }).waitFor();
    await page.route("**/api/item", (route) => route.fulfill({ json: { name: "routed" } }));
    expect(await page.evaluate(async () => (await fetch("/api/item")).json() as Promise<unknown>)).toEqual({
      name: "routed",
    });
  });
  await expect(
    runVisualCase("unrouted", desktop, async (page) => {
      await page.evaluate(() => fetch("/api/other").catch(() => undefined));
    })
  ).rejects.toThrow("https://visual.test/api/other");
}, 30000);

for (const phase of ["without a capture", "after the last capture"]) {
  it(
    "rejects a handled unmatched request " + phase,
    async () => {
      await expect(
        runVisualCase(phase, desktop, async (page, capture) => {
          if (phase === "after the last capture") await capture();
          await page.evaluate(async () => {
            const ledger = { pending: [], violations: [] as string[] };
            window.__visualNetworkLedger__ = ledger;
            window.fetch = async () => {
              ledger.violations.push("unmatched GET /unexpected");
              return new Response(null, { status: 503 });
            };
            await fetch("/unexpected");
          });
        })
      ).rejects.toThrow("unmatched GET /unexpected");
    },
    30000
  );
}

it("renders generic families, symbols and emoji in the pinned fonts", async () => {
  const samples = [
    ["serif", "a", "Liberation Serif"],
    ["sans-serif", "a", "Liberation Sans"],
    ["monospace", "a", "Liberation Mono"],
    ["system-ui", "a", "Liberation Sans"],
    ["monospace", "↻", "DejaVu Sans"],
    ["monospace", "🔥", "Noto Color Emoji"],
  ];
  await runVisualCase("fonts", desktop, async (page) => {
    await page.setContent(samples.map(([family, text]) => `<p style="font-family: ${family}">${text}</p>`).join(""));
    const session = await page.context().newCDPSession(page);
    await session.send("DOM.enable");
    await session.send("CSS.enable");
    const { root } = await session.send("DOM.getDocument");
    const { nodeIds } = await session.send("DOM.querySelectorAll", { nodeId: root.nodeId, selector: "p" });
    const used = [];
    for (const nodeId of nodeIds) {
      const { fonts } = await session.send("CSS.getPlatformFontsForNode", { nodeId });
      used.push(fonts.map((font) => font.familyName));
    }
    expect(used).toEqual(samples.map(([, , font]) => [font]));
  });
});

function readRecords(): { role: string; checkpoint: string | null; path: string }[] {
  const root = join(output, "test-outputs");
  return readdirSync(join(root, "records")).map((name) => {
    const record = JSON.parse(readFileSync(join(root, "records", name), "utf8")) as {
      role: string;
      checkpoint: string | null;
      path: string;
    };
    return { ...record, path: join(root, record.path) };
  });
}

it("pairs viewport and element screenshots with pre-capture diagnostics", async () => {
  await runVisualCase("pair", desktop, async (page, capture) => {
    await capture();
    await capture({ target: page.getByRole("button"), checkpoint: "button" });
  });
  const records = readRecords();
  expect(records).toHaveLength(4);
  for (const checkpoint of [null, "button"]) {
    const pair = records.filter((record) => record.checkpoint === checkpoint);
    expect(pair.map((record) => record.role).sort()).toEqual(["diagnostics", "screenshot"]);
    const record = pair.find((record) => record.role === "diagnostics");
    if (!record) throw new Error("Missing capture diagnostics");
    expect(JSON.parse(readFileSync(record.path, "utf8"))).toMatchObject({
      case_id: "pair",
      checkpoint,
      sample: "before_screenshot",
      viewport: { width: desktop.width, height: desktop.height },
      target: checkpoint ? { tag: "button" } : null,
    });
  }
}, 30000);

it("reports how long the page stalled when a case fails", async () => {
  await expect(
    runVisualCase("stalled", desktop, async (page) => {
      // Hold the main thread well past the page's 100 ms lag timer.
      await page.evaluate(() => {
        const end = performance.now() + 600;
        while (performance.now() < end);
      });
      await page.waitForFunction(() => (window.__visualMainThreadLag__?.longestMs ?? 0) > 400);
      throw new Error("stalled case failed");
    })
  ).rejects.toThrow("stalled case failed");
  const record = readRecords().find((record) => record.role === "diagnostics" && record.checkpoint === "failure");
  if (!record) throw new Error("Missing failure diagnostics");
  const report = JSON.parse(readFileSync(record.path, "utf8")) as {
    page_main_thread: { longestMs: number };
    busiest_processes: { type: string | null }[];
  };
  expect(report.page_main_thread.longestMs).toBeGreaterThan(400);
  // The renderer that ran the loop is the busiest process.
  expect(report.busiest_processes[0]?.type).toBe("renderer");
}, 30000);

it("moves the whole clock when a fixture replaces Date.now", async () => {
  await runVisualCase("clock", desktop, async (page) => {
    const now = await page.evaluate(() => {
      Date.now = () => Date.UTC(2026, 0, 2);
      return new Date().toISOString();
    });
    expect(now).toBe("2026-01-02T00:00:00.000Z");
  });
}, 30000);

it("mints the same UUIDs in every run, and new ones after a reload", async () => {
  const runs: string[][] = [];
  for (const run of ["first", "second"]) {
    await runVisualCase(run, desktop, async (page) => {
      const mint = () => page.evaluate(() => crypto.randomUUID());
      const minted = [await mint(), await mint()];
      await page.reload();
      runs.push([...minted, await mint()]);
    });
  }
  expect(new Set(runs[0]).size).toBe(3);
  expect(runs[1]).toEqual(runs[0]);
}, 30000);
