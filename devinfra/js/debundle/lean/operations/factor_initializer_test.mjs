import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.dirname(process.env.CONFIG);
const plan = path.join(fixture, "plan.yaml");
const tmp = process.env.TEST_TMPDIR;

function run(name, selectedPlans, flags = [], source = path.join(fixture, "main.js")) {
  const out = path.join(tmp, name);
  const args = [
    ...flags,
    "--spec-config",
    process.env.CONFIG,
    "--modules-root",
    path.join(fixture, "modules"),
    "--chunk",
    "main=main.js",
    ...selectedPlans.flatMap((selected) => ["--factor-initializer", selected]),
    source,
    out,
  ];
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

test("publish a checked helper at an existing owner and call it in the retained declaration", async () => {
  const { out, status, verdict } = run("accepted", [plan]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, undefined);
  const body = verdict.initializer;
  assert.equal(body.binding, "result");
  assert.equal(body.source, "main.js");
  assert.equal(body.unit, 2);
  assert.equal(body.target, "main/logic.mjs");
  assert.match(body.guarantee, /^private-row-projected\//);
  assert.deepEqual(
    verdict.moves.map((move) => move.units),
    [[0]]
  );
  assert.match(readFileSync(path.join(out, body.source), "utf8"), /var result = initialize\(\);/);
  writeFileSync(path.join(out, "package.json"), '{"type":"module"}');
  const caller = await import(pathToFileURL(path.join(out, body.source)));
  const provider = await import(pathToFileURL(path.join(out, body.target)));
  assert.deepEqual(Object.keys(caller), ["factory", "result"]);
  assert.equal(caller.result, 42);
  assert.equal(provider.initialize(), 42);
});

test("a refused finalizer removes its staged tree", () => {
  const colliding = path.join(tmp, "colliding.yaml");
  writeFileSync(colliding, readFileSync(plan, "utf8").replace("helper: initialize", "helper: factory"));
  const { out, status, verdict } = run("rejected", [colliding]);
  assert.equal(status, 1);
  assert.match(verdict.reason, /helper name already occurs/);
  assert.equal(existsSync(out), false);
  assert.ok(readdirSync(tmp).every((name) => !name.startsWith(".split-proof-")));
});

test("refuse a constructor frame map that would describe the intermediate output", () => {
  const { out, status, verdict } = run("stale-map", [plan], ["--frame-map"]);
  assert.equal(status, 1);
  assert.match(verdict.reason, /--frame-map/);
  assert.equal(existsSync(out), false);
});

const pair = path.join(fixture, "pair/main.js");
const first = path.join(fixture, "first.yaml");
const second = path.join(fixture, "second.yaml");

test("check the full two-site output, including a throw at the first call", async () => {
  // Apply the plans in reverse. Calls still execute in original source order.
  const { out, status, verdict } = run("two-sites", [second, first], [], pair);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.initializer, undefined);
  assert.match(verdict.guarantee, /^private-rows-projected\//);
  assert.deepEqual(
    verdict.initializers.map(({ unit, binding }) => [unit, binding]),
    [
      [4, "second"],
      [2, "first"],
    ]
  );
  assert.equal(new Set(verdict.initializers.map(({ privateRow }) => privateRow)).size, 2);
  writeFileSync(path.join(out, "package.json"), '{"type":"module"}');
  const original = path.join(tmp, "original-pair.mjs");
  copyFileSync(pair, original);
  const previous = Object.getOwnPropertyDescriptor(globalThis, "initializerProbe");
  const sentinel = new Error("first initializer failed");
  try {
    for (const module of [original, path.join(out, "main.js")]) {
      const calls = [];
      globalThis.initializerProbe = (name) => calls.push(name);
      const loaded = await import(pathToFileURL(module));
      assert.deepEqual(Object.keys(loaded), ["factory", "first", "second"]);
      assert.equal(loaded.first, 42);
      assert.equal(loaded.second, 42);
      assert.deepEqual(calls, ["first", "second"]);
      calls.length = 0;
      globalThis.initializerProbe = (name) => {
        calls.push(name);
        throw sentinel;
      };
      const throwing = pathToFileURL(module);
      throwing.search = "throw";
      await assert.rejects(import(throwing), (error) => error === sentinel);
      assert.deepEqual(calls, ["first"]);
    }
  } finally {
    if (previous) Object.defineProperty(globalThis, "initializerProbe", previous);
    else delete globalThis.initializerProbe;
  }
});

test("two selectors claiming the same initializer refuse the entire batch", () => {
  const alias = path.join(tmp, "alias.yaml");
  writeFileSync(alias, readFileSync(first, "utf8").replace("initializeFirst", "anotherHelper"));
  const { out, status, verdict } = run("duplicate", [first, alias], [], pair);
  assert.equal(status, 1);
  assert.match(verdict.reason, /duplicate initializer site main.js.*2/);
  assert.equal(existsSync(out), false);
});
