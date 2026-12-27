import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { certifyEquivalence, debundle, hostFlags, stageMove, strictRefusal } from "../../check_move.mjs";

const base = hostFlags({ root_url: "/$app/root/" });

function stage(source, units, layout, files = {}) {
  const staged = stageMove(source, units, { target: "moved.mjs", importOrder: [], ...layout });
  for (const [name, text] of Object.entries(files)) writeFileSync(path.join(path.dirname(staged.entry), name), text);
  return staged;
}

test("read absolute requests below the root URL as requests for graph files", () => {
  const middle = 'import { leaf } from "/$app/root/leaf.mjs"; export { leaf };\n';
  const { entry, operation, out } = stage(
    `import { leaf } from "/$app/root/middle.mjs";
    function read() { return leaf; }
    export const seen = read();`,
    [1],
    {
      target: "lib/moved.mjs",
      importOrder: ["middle.mjs"],
      imports: { "entry.mjs": ["middle.mjs", "lib/moved.mjs"] },
    },
    { "middle.mjs": middle, "leaf.mjs": "const leaf = 7; export { leaf };\n" }
  );
  const verdict = certifyEquivalence([...base, entry, operation, out]);
  assert.equal(verdict.rootUrl, "/$app/root/");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "leaf.mjs", "lib/moved.mjs", "middle.mjs"]);
  assert.match(readFileSync(path.join(out, "lib/moved.mjs"), "utf8"), /from "\.\.\/middle\.mjs"/);
  assert.equal(readFileSync(path.join(out, "middle.mjs"), "utf8"), middle);
});

test("refuse an effect moved ahead of a file requested by its absolute path", () => {
  const { entry, operation, out } = stage(
    'import "/$app/root/first.mjs"; globalThis.effect = 1;',
    [1],
    { imports: { "entry.mjs": ["moved.mjs", "first.mjs"] } },
    { "first.mjs": "globalThis.hook?.();\n" }
  );
  assert.match(certifyEquivalence([...base, entry, operation, out], 1).reason, /may change places/);
});

for (const [name, flags, request] of [
  ["no root URL is given", [], "/$app/root/leaf.mjs"],
  ["the request is outside the root URL", base, "/$other/leaf.mjs"],
  ["the request leaves the root URL", base, "/$app/root/../leaf.mjs"],
]) {
  test(`refuse an absolute request when ${name}`, () => {
    const { entry, operation, out } = stage(
      `import "${request}"; const a = 1; export { a };`,
      [1],
      { imports: { "entry.mjs": ["leaf.mjs", "moved.mjs"] } },
      { "leaf.mjs": "" }
    );
    strictRefusal([...flags, entry, operation, out]);
    assert.equal(existsSync(out), false);
  });
}

test("move an absolute import() below the root URL to another directory", async () => {
  const { entry, operation, out } = stage(
    `const load = () => import("/$app/root/lazy.mjs");
    const elsewhere = () => import("/$other/lazy.mjs");
    export { load, elsewhere };`,
    [0],
    { target: "lib/moved.mjs", imports: { "entry.mjs": ["lib/moved.mjs"] } }
  );
  certifyEquivalence([...base, entry, operation, out]);
  writeFileSync(path.join(out, "lazy.mjs"), "export const value = 7;\n");
  const { load } = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.equal((await load()).value, 7);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\("\/\$other\/lazy\.mjs"\)/);
});

for (const [name, flags, request] of [
  ["without a root URL", [], "/$app/root/lazy.mjs"],
  ["outside the root URL", base, "/$other/lazy.mjs"],
]) {
  test(`keep an absolute import() ${name} in its module`, () => {
    const { entry, operation, out } = stage(`const load = () => import("${request}"); export { load };`, [0], {
      target: "lib/moved.mjs",
      imports: { "entry.mjs": ["lib/moved.mjs"] },
    });
    const verdict = certifyEquivalence([...flags, entry, operation, out], 1);
    assert.match(verdict.reason, /uses import\(\) or import\.meta and must stay/);
  });
}

for (const [request, status] of [
  ["file:///$app/root/lazy.mjs", 1],
  ["FILE://localhost/$app/root/%6Cazy.mjs?q#f", 1],
  ["file:/$app/root/lazy.mjs", 1],
  ["file://%6Cocalhost/$app/root/lazy.mjs", 1],
  ["file:$app/root/lazy.mjs", 1],
  ["file:lazy.mjs", 0],
  ["file:./lazy.mjs", 0],
  ["file:///$app/other/lazy.mjs", 0],
]) {
  test('reserve the path of import("' + request + '") under the served root', () => {
    const { entry, operation, out } = stage(
      "function load() { return import(" + JSON.stringify(request) + "); } const a = 1; export { load, a };",
      [1],
      { target: "lazy.mjs", imports: { "entry.mjs": ["lazy.mjs"] } }
    );
    const verdict = certifyEquivalence([...base, entry, operation, out], status);
    if (status === 1) assert.match(verdict.reason, /is requested by import\(\)/);
  });
}

test("refuse a new module at a path that an absolute import() requests", () => {
  for (const [target, status] of [
    ["lazy.mjs", 1],
    ["other.mjs", 0],
  ]) {
    const { entry, operation, out } = stage(
      'function load() { return import("/$app/root/lazy.mjs"); } const a = 1; export { load, a };',
      [1],
      { target, imports: { "entry.mjs": [target] } }
    );
    const verdict = certifyEquivalence([...base, entry, operation, out], status);
    if (status === 1) assert.match(verdict.reason, /`lazy\.mjs` is requested by import\(\)/);
  }
});

const app = hostFlags({ root_url: "/app/" });

for (const [provider, used] of [
  ["/* /app/ */", false],
  ['import "/a\\x70p/new.mjs";', true],
  ['export const load = () => import("/a\\x70p/new.mjs");', true],
  ['export const load = () => import("./new.mjs");', false],
  ['export const load = () => import("file:///a%70p/new.mjs");', true],
  ['export function load() { return import.meta.require("/a\\x70p/new.mjs"); }', true],
]) {
  test(`report root_url resolution with and without a stand-in: ${provider}`, () => {
    const { entry, operation, out } = stage(
      'import "./provider.mjs"; export const a = 1;',
      [1],
      { imports: { "entry.mjs": ["provider.mjs", "moved.mjs"] } },
      { "provider.mjs": provider, "new.mjs": "" }
    );
    for (const flags of [[], ["--placement-only"]]) {
      const { hostEntries, warnings = [] } = debundle([...app, ...flags, entry, operation, out + flags.length]);
      assert.deepEqual(hostEntries, [{ key: "root_url", entry: "/app/", used }]);
      assert.equal(
        warnings.some(({ kind }) => kind === "host_lines_unused"),
        !used
      );
    }
  });
}

for (const [request, status, target = "part.mjs"] of [
  ['import("//localhost/app/new.mjs")', 1, "new.mjs"],
  ['import("///app/new.mjs")', 1, "new.mjs"],
  ['import("//app/new.mjs")', 0, "new.mjs"],
  ['import("file:///app/part.mjs")', 1],
  ['import("FILE://%6Cocalhost/app/p%61rt.mjs?q#f")', 1],
  ['import("file:app/part.mjs")', 1],
  ['import("file:///app2/part.mjs")', 0],
  ['import("file:///app/other.mjs")', 0],
  ['import.meta.require("/app/part.mjs")', 1],
  ['import.meta.require("/app2/part.mjs")', 0],
  ['import.meta.require("/app/other.mjs")', 0],
]) {
  test(`preview and startup agree on an untouched dependency's ${request}`, () => {
    const { entry, operation, out } = stage(
      'import "./provider.mjs"; export const a = 1;',
      [1],
      { target, imports: { "entry.mjs": ["provider.mjs", target] } },
      { "provider.mjs": `export function load() { return ${request}; }` }
    );
    for (const [mode, flags] of [
      ["certified_startup", []],
      ["placement_only", ["--placement-only"]],
    ]) {
      const dir = out + "-" + mode;
      const verdict = debundle([...app, ...flags, entry, operation, dir], status);
      assert.equal(verdict.mode, mode);
      if (status === 1) {
        assert.ok(verdict.reason.includes(`\`${target}\` is requested by import()`), verdict.reason);
        assert.equal(existsSync(dir), false);
      } else {
        assert.equal(verdict.guarantee, "all_outcomes");
        assert.ok(existsSync(path.join(dir, target)));
      }
    }
  });
}

test("a YAML comment cannot hide a requested target after an apostrophe in the root URL", () => {
  const { entry, operation, out } = stage(
    `function load() { return import("/team's/app/new.mjs"); } const a = 1; export { load, a };`,
    [1],
    { target: "new.mjs", imports: { "entry.mjs": ["new.mjs"] } }
  );
  const host = path.join(path.dirname(entry), "host.yaml");
  writeFileSync(host, "host:\n  root_url: /team's/app/ # docs/\n");
  const verdict = certifyEquivalence(["--host", host, entry, operation, out], 1);
  assert.equal(verdict.rootUrl, "/team's/app/");
  assert.match(verdict.reason, /`new\.mjs` is requested by import\(\)/);
});

for (const [request, flags, status] of [
  ["../app/new.mjs", app, 1],
  ["/app/../app/new.mjs", app, 1],
  ["/other/../app/new.mjs", app, 1],
  ["../../../app/n%65w.mjs?x#y", app, 1],
  ["../other/new.mjs", app, 0],
  ["/app/../other/new.mjs", app, 0],
  ["//app/new.mjs", app, 0],
  ["../app/new.mjs", [], 0],
  ["/app/../app/new.mjs", [], 0],
]) {
  test(`check new.mjs against import("${request}") ${flags.length ? "under /app/" : "without a root URL"}`, () => {
    const { entry, operation, out } = stage(
      `function load() { return import("${request}"); } const a = 1; export { load, a };`,
      [1],
      { target: "new.mjs", imports: { "entry.mjs": ["new.mjs"] } }
    );
    const verdict = certifyEquivalence([...flags, entry, operation, out], status);
    if (status === 1) {
      assert.match(verdict.reason, /`new\.mjs` is requested by import\(\)/);
      assert.equal(existsSync(out), false);
    }
  });
}
