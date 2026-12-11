// Run the Excalidraw graph in the probe's worlds: with `main` and `editor`
// lowered and the rest as stand-ins (the CLI's default), and fully lowered.
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const jsList = process.env.EXCALIDRAW_INPUTS.split(" ").find((file) => file.endsWith("/js-files.txt"));
const original = new Map(
  readFileSync(jsList, "utf8")
    .trimEnd()
    .split("\n")
    .map((line) => line.split("\t"))
    .map(([staged, built = staged]) => [staged.replace(/\.js$/, ""), built])
);
const lowered = ["main", "editor"].map((chunk) => original.get(chunk));
console.log(JSON.stringify({ chunks: Object.fromEntries(original) }));
for (const args of [["--lowered", lowered.join(",")], []]) {
  const r = spawnSync(process.env.PROBE, [...args, path.join(bundle, "main.js")], {
    encoding: "utf8",
    maxBuffer: 1 << 28,
  });
  console.log(JSON.stringify({ args, status: r.status, stderr: r.stderr.slice(0, 4000) }));
  console.log(r.stdout);
}

// Top-level units of the lowered chunks (one per declarator, as the CLI's
// parser numbers them), with the names each declares and whether its source
// mentions `Symbol.for`. `snippets`: the source of units that do, and of the
// units declaring `names` given on the command line.
const { parse } = await import("acorn");
const wanted = new Set(process.argv.slice(2));
for (const [chunk, file] of [
  ["editor", original.get("editor")],
  ["main", original.get("main")],
]) {
  const source = readFileSync(path.join(bundle, file), "utf8");
  const ast = parse(source, { ecmaVersion: "latest", sourceType: "module" });
  const units = [];
  const names = (pattern) =>
    pattern.type === "Identifier"
      ? [pattern.name]
      : pattern.type === "ClassDeclaration" || pattern.type === "FunctionDeclaration"
        ? [pattern.id?.name]
        : [];
  for (const node of ast.body) {
    const decl = node.type === "ExportNamedDeclaration" && node.declaration ? node.declaration : node;
    if (decl.type === "VariableDeclaration")
      for (const d of decl.declarations)
        units.push({ names: names(d.id), start: d.start, end: d.end, type: decl.kind });
    else units.push({ names: names(decl), start: node.start, end: node.end, type: node.type });
  }
  const rows = units.map((u, i) => {
    const text = source.slice(u.start, u.end);
    return [i, u.names.join(","), u.type, text.includes("Symbol.for") ? 1 : 0, text.length];
  });
  console.log(JSON.stringify({ chunk, file, units: rows }));
  for (const [i, u] of units.entries()) {
    const text = source.slice(u.start, u.end);
    if (text.includes("Symbol.for") || u.names.some((n) => wanted.has(n)))
      console.log(JSON.stringify({ chunk, unit: i, names: u.names, text: text.slice(0, 600) }));
  }
}
