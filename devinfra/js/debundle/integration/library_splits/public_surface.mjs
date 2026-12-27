import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { pathToFileURL } from "node:url";
import { promisify } from "node:util";

const run = promisify(execFile);

// Observe the namespace, its data exports and their prototypes. Never read
// through accessors or pass a library object to JSON.stringify (toJSON).
export function surface(api) {
  const ids = new Map();
  function describe(value) {
    if (value === null) return null;
    const type = typeof value;
    if (type !== "function" && type !== "object" && type !== "symbol")
      return [type, Object.is(value, -0) ? "-0" : String(value)];
    if (!ids.has(value)) ids.set(value, ids.size);
    if (type === "symbol") return [type, ids.get(value), Symbol.keyFor(value), String(value)];
    return [type, ids.get(value)];
  }

  const rows = [];
  const seen = new Set();
  function visit(value, path) {
    if (value === null || !["function", "object"].includes(typeof value) || seen.has(value)) return;
    seen.add(value);
    for (const key of Reflect.ownKeys(value)) {
      const d = Object.getOwnPropertyDescriptor(value, key);
      const label = [...path, String(key)];
      // The presentation contract permits a binding rename to change function.name.
      const data = typeof value === "function" && key === "name" ? null : describe(d.value);
      const contents = Object.hasOwn(d, "value")
        ? ["data", d.writable, data]
        : ["accessor", describe(d.get), describe(d.set)];
      rows.push([label, describe(key), d.enumerable, d.configurable, ...contents]);
      if (path.length === 0 || key === "prototype" || (path.length === 1 && path[0] === "semver")) {
        visit(d.value, label);
      }
    }
  }
  visit(api, []);
  return rows;
}

export async function observe(file) {
  const { stdout } = await run(process.execPath, [import.meta.filename, file], { maxBuffer: 8 << 20 });
  return JSON.parse(stdout);
}

export async function compare(original, file, label) {
  const actual = await observe(file);
  for (let i = 0; i < Math.max(actual.length, original.length); i++) {
    assert.deepEqual(actual[i], original[i], `${label}: ${original[i]?.[0].join(".")} at row ${i}`);
  }
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const api = await import(pathToFileURL(process.argv[2]).href);
  process.stdout.write(JSON.stringify(surface(api)));
}
