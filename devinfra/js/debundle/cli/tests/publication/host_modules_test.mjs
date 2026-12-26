import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { certifyEquivalence, hostFlags, stageMove, strictRefusal } from "../../check_move.mjs";

const hosts = (...names) => hostFlags({ modules: names });

function refuse(source, units, layout, reason) {
  const { entry, operation, out } = stageMove(source, units, { target: "moved.mjs", ...layout });
  const verdict = certifyEquivalence([...hosts("node:path", "os"), entry, operation, out], 1);
  assert.match(verdict.reason, reason);
}

test("move functions that use named, default and namespace imports of host modules", () => {
  const source = `import { basename as base, sep } from "node:path";
    import * as paths from "node:path";
    import system, { EOL } from "os";
    import "node:events";
    function name(p) { return base(p) + sep; }
    function directory(p) { return paths.dirname(p) + (system.EOL === EOL); }
    export const seen = [name("/a/b"), directory("/a/b")];
    export { name };`;
  const { entry, operation, out } = stageMove(source, [4, 5], {
    target: "lib/moved.mjs",
    importOrder: ["node:path", "host:os"],
    imports: { "entry.mjs": ["node:path", "host:os", "node:events", "lib/moved.mjs"] },
  });
  const verdict = certifyEquivalence([...hosts("node:path", "os", "node:events"), entry, operation, out]);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "lib/moved.mjs"]);
  assert.deepEqual(verdict.hostModules, ["node:path", "os", "node:events"]);
  const moved = readFileSync(path.join(out, "lib/moved.mjs"), "utf8");
  assert.deepEqual(
    [...moved.matchAll(/from "([^"]+)"/g)].map((m) => m[1]),
    ["node:path", "node:path", "os"]
  );
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { seen: ["b/", "/atrue"] } });
  }
});

test("refuse a host module that the host section does not name", () => {
  const { entry, operation, out } = stageMove('import "node:path"; const a = 1; export { a };', [1], {
    target: "moved.mjs",
    importOrder: [],
    imports: { "entry.mjs": ["node:path", "moved.mjs"] },
  });
  assert.match(
    strictRefusal([entry, operation, out]).reason,
    /`node:path` is not a file of the input graph; add it to `modules`/
  );
  assert.equal(existsSync(out), false);
});

test("refuse an effect moved ahead of a host module's evaluation", () => {
  refuse(
    'import "node:path"; globalThis.effect = 1;',
    [1],
    { importOrder: [], imports: { "entry.mjs": ["moved.mjs", "node:path"] } },
    /may change places/
  );
});

test("refuse a read of a host export moved ahead of unknown code", () => {
  refuse(
    'import { sep } from "node:path"; globalThis.hook?.(); const seen = sep; export { seen };',
    [2],
    { importOrder: ["node:path"], imports: { "entry.mjs": ["node:path", "moved.mjs"] } },
    /statement 2 of entry\.mjs \(`seen`\) may move past statement 1 of entry\.mjs/
  );
});

test("refuse to move the unit that stands for a host module", () => {
  const { entry, operation, out } = stageMove('import "node:path"; const a = 1; export { a };', [0], {
    target: "moved.mjs",
    importOrder: [],
    imports: { "entry.mjs": ["node:path"], "node:path": ["moved.mjs"] },
  });
  const log = JSON.parse(readFileSync(operation, "utf8"));
  log[0].source = "node:path";
  writeFileSync(operation, JSON.stringify(log));
  const verdict = certifyEquivalence([...hosts("node:path"), entry, operation, out], 1);
  assert.match(verdict.reason, /host module node:path cannot be split or renamed/);
});

const lazy = `const top = 1;
function loadPath() { return import("node:path"); }
const loadBelow = async (name) => (await import(\`fs/\${name}\`)).access;
export const seen = [top, typeof loadPath, typeof loadBelow];
export { loadPath, loadBelow };`;

test("move functions that load host modules with import()", async () => {
  const { entry, operation, out } = stageMove(lazy, [1, 2], {
    target: "lib/moved.mjs",
    importOrder: [],
    imports: { "entry.mjs": ["lib/moved.mjs"] },
  });
  const verdict = certifyEquivalence([...hosts("node:path", "fs/"), entry, operation, out]);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.match(readFileSync(path.join(out, "lib/moved.mjs"), "utf8"), /import\("node:path"\)[^]*import\(`fs\/\$\{/);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { loadPath, loadBelow } = await import(file);
    assert.equal((await loadPath()).basename("/a/b"), "b");
    assert.equal(typeof (await loadBelow("promises")), "function");
  }
});

for (const [name, request, modules] of [
  ["a module that is not listed", '"node:os"', ["node:path"]],
  ["a module below an entry without a final slash", '"fs/promises"', ["fs"]],
  ["a template below an entry without a final slash", "`fs/${name}`", ["fs"]],
  ["a template that starts above the entry", "`f${name}`", ["fs/"]],
  ["a template that reads import.meta", "`fs/${import.meta.url}`", ["fs/"]],
  ["a computed name", "name", ["fs/", "node:path"]],
  ["import options", '"node:path", { with: {} }', ["node:path"]],
]) {
  test(`import() stays in its file with ${name}`, () => {
    const source = `const load = (name) => import(${request});\nexport { load };`;
    const { entry, operation, out } = stageMove(source, [0], {
      target: "moved.mjs",
      importOrder: [],
      imports: { "entry.mjs": ["moved.mjs"] },
    });
    const { reason } = certifyEquivalence([...hosts(...modules), entry, operation, out], 1);
    assert.match(reason, /unit 0 uses import\(\) or import\.meta and must stay/);
  });
}

test("import() of a host module does not move past an unknown call", () => {
  const source = 'globalThis.hook?.(); const loaded = import("node:path"); export { loaded };';
  const { entry, operation, out } = stageMove(source, [1], {
    target: "moved.mjs",
    importOrder: [],
    imports: { "entry.mjs": ["moved.mjs"] },
  });
  const { reason } = certifyEquivalence([...hosts("node:path"), entry, operation, out], 1);
  assert.match(reason, /`loaded`/);
});
