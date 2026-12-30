import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../testing/frontend_visual/visual_page";
import type {
  ClustersListResponse,
  ExampleDetailResponse,
  FileContentResponse,
  FileTreeResponse,
  MeResponse,
  SnapshotDetailResponse,
  SnapshotsListResponse,
} from "../src/lib/schema";
import type {} from "./navigation.fixture";
import { VIEWPORT } from "./viewport";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const SLUG = "example/2026-01-01";
const FILE = "src/auth/login #1?100%2F.py";
const ENCODED_FILE = "src/auth/login%20%231%3F100%252F.py";
const CREATED_AT = "2026-01-01T00:00:00Z";
const VIEWER: MeResponse = { email: "viewer@example.test" };

const truePositive = (tpId: string, rationale: string, startLine: number) => ({
  tp_id: tpId,
  rationale,
  created_at: CREATED_AT,
  occurrences: [
    {
      occurrence_id: "example-occurrence",
      locations: [{ file: FILE, start_line: startLine }],
      note: null,
      critic_scopes_expected_to_recall: [],
      match_file_restriction: null,
    },
  ],
});
const snapshot: SnapshotDetailResponse = {
  slug: SLUG,
  split: "valid",
  created_at: CREATED_AT,
  true_positives: [
    truePositive("example-issue", "Example issue", 95),
    truePositive("other-issue", "Different issue with the same occurrence ID", 2),
  ],
  false_positives: [],
};
const snapshots: SnapshotsListResponse = {
  snapshots: [{ slug: SLUG, split: "valid", created_at: CREATED_AT, tp_count: 2, fp_count: 0 }],
};
const tree: FileTreeResponse = {
  tree: [{ path: "README.md", name: "README.md", is_dir: false, tp_count: 0, fp_count: 0 }],
};
const clusters: ClustersListResponse = { clusters: [] };
const example: ExampleDetailResponse = {
  snapshot_slug: SLUG,
  example_kind: "file_set",
  files_hash: "eefac986",
  split: "valid",
  recall_denominator: 1,
  files: [FILE],
  definitions: [],
  credit_stats: null,
};

/** Answers the snapshot's requests and returns the file paths requested, as sent. */
async function serveSnapshot(page: Page): Promise<string[]> {
  const responses: Record<string, unknown> = {
    "/auth/me": VIEWER,
    "/api/gt/snapshots": snapshots,
    [`/api/gt/snapshots/${SLUG}`]: snapshot,
    [`/api/gt/snapshots/${SLUG}/tree`]: tree,
    [`/api/gt/snapshots/${SLUG}/clusters`]: clusters,
    "/api/stats/occurrences": { occurrences: [] },
    "/api/stats/examples": example,
  };
  const fileRequests: string[] = [];
  await page.route(/\/(auth\/me|api\/.*)$|\/api\/.*\?/, async (route) => {
    const { pathname } = new URL(route.request().url());
    const [, file] = pathname.split("/files/");
    if (file) {
      fileRequests.push(pathname);
      const path = decodeURIComponent(file);
      const lines =
        path === "README.md" ? ["# Routing example"] : [...Array<string>(94).fill("pass"), "# Encoded routing example"];
      const content: FileContentResponse = { path, content: lines.join("\n"), line_count: lines.length };
      await route.fulfill({ json: content });
      return;
    }
    if (!(pathname in responses)) throw new Error(`Unexpected request: ${pathname}`);
    await route.fulfill({ json: responses[pathname] });
  });
  return fileRequests;
}

async function goToHash(page: Page, hash: string) {
  await page.evaluate((hash) => {
    window.location.hash = hash;
  }, hash);
}
const clipboard = (page: Page) => page.evaluate(() => navigator.clipboard.readText());

visual("hash_navigation", VIEWPORT, async (page, capture) => {
  const fileRequests = await serveSnapshot(page);
  await page.evaluate(() => window.propsApp.mountApp("/#/missing"));
  await expect(page.getByRole("heading", { name: "Page Not Found" })).toBeVisible();
  await page.getByRole("link", { name: "Ground Truth", exact: true }).click();
  await page.getByRole("cell", { name: SLUG, exact: true }).click();
  await expect(page.getByRole("heading", { name: SLUG, exact: true })).toBeVisible();
  await goToHash(page, `/snapshots/${SLUG}/example-issue/example-occurrence?file=README.md`);
  await expect(page.getByText("# Routing example", { exact: true })).toBeVisible();
  await capture({ checkpoint: "file-from-hash-query", target: page.locator(".mantine-AppShell-root") });

  await page.getByRole("tab", { name: "True Positives (2)" }).click();
  const occurrenceLink = page.getByRole("link", { name: "example-issue/example-occurrence" });
  await expect(occurrenceLink).toHaveAttribute(
    "href",
    `#/snapshots/${SLUG}/example-issue/example-occurrence?file=${encodeURIComponent(FILE)}`
  );
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  const occurrenceUrl = await occurrenceLink.evaluate((link) => (link as HTMLAnchorElement).href);
  await page.getByRole("button", { name: "Copy URL", exact: true }).click();
  await expect(page.getByText("Copied!", { exact: true })).toBeVisible();
  expect(await clipboard(page)).toBe(occurrenceUrl);

  await occurrenceLink.click();
  await expect(page.getByText("# Encoded routing example", { exact: true })).toBeVisible();
  const selectedMarker = page.getByRole("button", { name: "example-issue/example-occurrence TP" });
  await expect(selectedMarker).toBeInViewport();
  // Only the issue named in the link should carry the selection ring.
  const highlighted = page.locator(".ring-2").getByRole("button");
  await expect(highlighted).toHaveCount(1);
  await expect(selectedMarker.and(highlighted)).toBeVisible();
  await page.evaluate(() => navigator.clipboard.writeText(""));
  await selectedMarker.click();
  await page.getByRole("button", { name: "Copy Link", exact: true }).click();
  await expect(page.getByText("Copied!", { exact: true })).toBeVisible();
  expect(await clipboard(page)).toBe(occurrenceUrl);
  expect(fileRequests.at(-1)).toBe(`/api/gt/snapshots/${SLUG}/files/${ENCODED_FILE}`);

  await page.goBack();
  await expect(page.getByText("# Routing example", { exact: true })).toBeVisible();
  await page.goBack();
  await page.goBack();
  await expect(page.getByRole("cell", { name: SLUG, exact: true })).toBeVisible();
  await page.goForward();
  await expect(page.getByRole("heading", { name: SLUG, exact: true })).toBeVisible();

  await goToHash(page, `/examples?snapshot_slug=${SLUG}&example_kind=file_set&files_hash=eefac986`);
  await page.getByRole("link", { name: FILE, exact: true }).click();
  await expect(page.getByText("# Encoded routing example", { exact: true })).toBeVisible();
});

visual("rejected_token_returns_to_login", VIEWPORT, async (page) => {
  const url = "**/api/gt/snapshots/example/expired";
  await page.route(url + "/tree", (route) => route.fulfill({ json: { tree: [] } }));
  await page.route(url + "/clusters", (route) => route.fulfill({ json: clusters }));
  await page.route(url, (route) => route.fulfill({ status: 401, json: { detail: "Expired token" } }));
  const request = page.waitForRequest(url);
  await page.evaluate(() => window.propsApp.mountApp("/?token=expired-token#/snapshots/example/expired"));
  expect(await (await request).headerValue("authorization")).toBe("Bearer expired-token");
  await expect(page.getByRole("link", { name: "Sign in with Authentik" })).toBeVisible();
});

visual("runs_browser_sends_selected_filters", VIEWPORT, async (page) => {
  const runs = "**/api/runs?*";
  await page.route("**/auth/me", (route) => route.fulfill({ json: VIEWER }));
  await page.route(runs, (route) => route.fulfill({ json: { runs: [], total_count: 0 } }));
  await page.evaluate(() => window.propsApp.mountApp("/#/runs"));
  await expect(page.getByText("No runs found")).toBeVisible();

  await page.getByRole("combobox", { name: "Status", exact: true }).click();
  const byStatus = page.waitForRequest(runs);
  await page.getByRole("option", { name: "timed out", exact: true }).click();
  await byStatus;

  await page.getByRole("combobox", { name: "Agent Type", exact: true }).click();
  const byAgentType = page.waitForRequest(runs);
  await page.getByRole("option", { name: "grader", exact: true }).click();
  const { searchParams } = new URL((await byAgentType).url());
  expect(searchParams.getAll("status")).toEqual(["timed_out"]);
  expect(searchParams.getAll("agent_type")).toEqual(["grader"]);
});
