import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("extracting root and an independent record preserves the intervening alias", async () => {
  const { verdict, importOutput } = runSpec("alias_local");
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/values.mjs"]);
  const { copy, marker } = await importOutput();
  assert.equal(copy, 42);
  assert.deepEqual(marker, { tag: 7 });
});

test("extracting the alias preserves the intervening record", async () => {
  const { verdict, importOutput } = runSpec("alias_local", { entry: "reverse.mjs" });
  assert.deepEqual(verdict.modules.sort(), ["main/values.mjs", "reverse.mjs"]);
  const { copy, marker } = await importOutput();
  assert.deepEqual(copy, { tag: 7 });
  assert.equal(marker, 42);
});

test("extracting a read of the intervening alias would precede its initialization", () => {
  const { verdict } = runSpec("alias_local", { entry: "dependent.mjs", config: "from_entry.yaml", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
});

test("a computed marker can move before an independent constant call", async () => {
  const { entry, importOutput } = runSpec("alias_local", { entry: "call.mjs" });
  assert.equal((await importOutput("main/values.mjs")).marker, 12);
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { copy: 1, marker: 12 });
  }
});

test("a marker computed from the call result must stay after the call", async () => {
  const { entry, verdict } = runSpec("alias_local", {
    entry: "call_dependent.mjs",
    config: "from_entry.yaml",
    expected: 1,
  });
  assert.deepEqual({ ...(await import(entry)) }, { copy: 1, marker: 6 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
});

test("a startup call reads its initialized capture across an independent move", async () => {
  const { entry, importOutput } = runSpec("alias_local/snapshot", { config: "values.yaml", flags: ["--renames=off"] });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual([api.root, api.copy, api.make(), api.marker], [6, 8, 8, 10]);
  }
  assert.equal((await importOutput("main/values.mjs")).marker, 10);
});

test("moving the call before its captured var would publish NaN as the snapshot", () => {
  runSpec("alias_local/snapshot", { config: "snapshot.yaml", flags: ["--renames=off"], expected: 1 });
});

test("extract two nonadjacent bindings across an independent startup call", async () => {
  const { entry, importOutput } = runSpec("alias_local/pair", { flags: ["--renames=off"] });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual([api.anchor, api.first, api.second], [17, 7, 9]);
  }
  assert.equal((await importOutput("main/pair.mjs")).second, 9);
});

test("a moved call must not read the other call's result before initialization", async () => {
  const { entry } = runSpec("alias_local/pair", {
    entry: "dependent.mjs",
    config: "from_entry.yaml",
    flags: ["--renames=off"],
    expected: 1,
  });
  const api = await import(entry);
  assert.deepEqual([api.first, api.second], [7, 9]);
});

test("the order of suspended launches determines which alias value the reader returns", async () => {
  const fixture = "alias_local/suspended";
  const options = { ecmascript: true, flags: ["--renames=off"] };
  const { entry, importOutput, out } = runSpec(fixture, { ...options, config: "safe.yaml" });
  assert.equal(await (await import(entry)).result, 7);
  assert.equal(await (await importOutput()).result, 7);

  // Use the same checked module bodies in a fresh loader. Static imports start both calls
  // within one evaluation job; putting reader first lets it resume before the writer.
  const early = `
    import "./main/reader.mjs";
    import "./main/writer.mjs";
    import { result } from "./entry.mjs";
    process.stdout.write(String(await result));
  `;
  assert.equal(
    execFileSync(process.execPath, ["--input-type=module", "--eval", early], { cwd: out, encoding: "utf8" }),
    "34"
  );

  const { verdict } = runSpec(fixture, { ...options, config: "early.yaml", expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});
