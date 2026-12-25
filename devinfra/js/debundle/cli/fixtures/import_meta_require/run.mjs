// node --experimental-vm-modules run.mjs ENTRY: run ENTRY where `import.meta.require` logs each call, as Bun's
// function loads a file, and print the log with what the exported functions return.
import { readFileSync } from "node:fs";
import path from "node:path";
import { SourceTextModule } from "node:vm";

const log = [];
const modules = new Map();
function load(file) {
  if (!modules.has(file)) {
    modules.set(
      file,
      new SourceTextModule(readFileSync(file, "utf8"), {
        identifier: file,
        initializeImportMeta(meta) {
          meta.require = (request) => {
            const resolved = path.resolve(path.dirname(file), request);
            log.push(resolved);
            return { path: resolved };
          };
        },
      })
    );
  }
  return modules.get(file);
}
const entry = load(path.resolve(process.argv[2]));
await entry.link((specifier, referrer) => load(path.resolve(path.dirname(referrer.identifier), specifier)));
await entry.evaluate();
const { first, second } = entry.namespace;
console.log(JSON.stringify({ first, second: second(), log }));
