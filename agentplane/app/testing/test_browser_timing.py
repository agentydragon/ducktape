import json
from pathlib import Path

import pytest_bazel
from playwright.async_api import Page, Route

from agentplane.app.testing import browser_timing

# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)


async def test_saves_finished_and_unfinished_storage_steps_and_long_tasks(page: Page, tmp_path: Path) -> None:
    async def serve(route: Route) -> None:
        await route.fulfill(body="<!doctype html>", content_type="text/html")

    await page.route("**/*", serve)
    await page.add_init_script(path=browser_timing.script_path())
    await page.goto("https://browser-timing.test/")
    await page.evaluate("""async () => {
      const { indexedDB } = await navigator.storageBuckets.open("test-bucket");
      const done = (request) => new Promise((resolve) => (request.onsuccess = resolve));
      const opening = indexedDB.open("test-database");
      opening.onupgradeneeded = () => opening.result.createObjectStore("test-store");
      await done(opening);
      const transaction = opening.result.transaction("test-store");
      const store = transaction.objectStore("test-store");
      await done(store.get("missing"));
      // Requests made without a break hold the transaction open.
      const hold = () => (store.get("missing").onsuccess = hold);
      hold();
    }""")
    # Its own task: a long task is reported once it ends.
    await page.evaluate("""() => new Promise((resolve) => {
      new PerformanceObserver(resolve).observe({ type: "longtask" });
      setTimeout(() => {
        const until = performance.now() + 200;
        while (performance.now() < until);
      });
    })""")

    path = tmp_path / "timing.jsonl"
    await browser_timing.write(page, path)

    entries = [json.loads(line) for line in path.read_text().splitlines()]
    finished = {entry["step"] for entry in entries if entry["durationMs"] is not None}
    assert {"open bucket test-bucket", "open database test-database", "get test-store", "long task"} <= finished
    assert [entry["durationMs"] for entry in entries if entry["step"] == "readonly transaction test-store"] == [None]


if __name__ == "__main__":
    pytest_bazel.main()
