import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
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
