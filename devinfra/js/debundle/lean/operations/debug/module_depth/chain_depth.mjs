// Usage: node chain_depth.mjs N DIR && node DIR/entry.mjs
// Writes N modules that must evaluate in order m0…m(N-1). Each imports its
// predecessor first (bare), then lazily reads another module, so the graph is
// one SCC and the entry enters it at m(N-1). Prints `ordered true` when Node
// evaluates m0…m(N-1) in order. Fails with a RangeError when the loader's
// recursion exceeds the stack.
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";

const n = Number(process.argv[2]);
const dir = process.argv[3];
rmSync(dir, { recursive: true, force: true });
mkdirSync(dir, { recursive: true });
const write = (name, text) => writeFileSync(path.join(dir, name), text);
for (let i = 0; i < n; i++) {
  const target = (i + 1 + ((i * 7) % Math.max(n - 1, 1))) % n;
  const read = target === i ? (i + 1) % n : target;
  write(
    `m${i}.mjs`,
    (i > 0 ? `import "./m${i - 1}.mjs";\n` : "") +
      (read === i ? "" : `import { f${read} } from "./m${read}.mjs";\n`) +
      `export function f${i}(d) { return d > 0 ? f${read}(d - 1) : ${i}; }\n` +
      `globalThis.order.push(${i});\n`
  );
}
write("pre.mjs", "globalThis.order = [];\n");
write(
  "entry.mjs",
  `import "./pre.mjs";\nimport "./m${n - 1}.mjs";\n` +
    `const o = globalThis.order;\nconsole.log("ordered", o.length === ${n} && o.every((x, k) => x === k));\n`
);
