import { test } from "node:test";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";

import { certifyEquivalence } from "../../check_move.mjs";

// Every statement has an exact budget, so most of the time goes into finding
// budgets. Compare two sizes to see how the cost of one statement grows.
const groups = Number(process.argv[2]);

test(`moves constants past ${6 * groups} statements with exact budgets`, () => {
  const rows = [];
  const moved = [];
  for (let i = 0; i < groups; i++) {
    if (i % 5 === 4) moved.push(rows.length);
    rows.push(
      `const k${i} = ${i};`,
      `const o${i} = { a: ${i}, b: "x${i}" };`,
      `const f${i} = (x) => x + ${i};`,
      `let s${i} = k${i} + 1;`,
      `s${i} += f${i}(2);`,
      `o${i}.a = s${i};`
    );
  }
  rows.push(`export const result = [s0, s${groups - 1}];`);
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "statement-budgets-"));
  const entry = path.join(root, "entry.mjs");
  const modules = path.join(root, "modules");
  const moduleRoot = path.join(modules, "library");
  mkdirSync(moduleRoot, { recursive: true });
  writeFileSync(entry, rows.join("\n"));
  writeFileSync(path.join(root, "js-files.txt"), "entry.mjs\n");
  writeFileSync(
    path.join(moduleRoot, "moved.yaml"),
    `imports: []\nmembers:\n${moved.map((unit) => `  - selector: { binding: { name: k${unit / 6}, kind: variable_declarator } }`).join("\n")}\n`
  );
  const config = path.join(root, "config.yaml");
  writeFileSync(
    config,
    `main_chunk_id: main\ninputs: { root: ${JSON.stringify(root)}, js_list_path: ${JSON.stringify(path.join(root, "js-files.txt"))} }\nchunks:\n  main:\n    module_roots: [library]\n    unassigned_mode: { kind: inline_in_entry }\n    import_order: [moved]\n    imports: [{ module: moved }]\n`
  );
  certifyEquivalence([
    "--spec-config",
    config,
    "--modules-root",
    modules,
    "--chunk",
    "main=entry.mjs",
    entry,
    path.join(root, "out"),
  ]);
});
