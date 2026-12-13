// Run :prefix <bundle.json> <n> > prefix.json with an absolute input path.
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { topLevelStatements } from "../frontend/scope_metadata.mjs";
import { parseModule } from "../native_js/parse_module.mjs";

const [file, n] = process.argv.slice(2);
const program = JSON.parse(readFileSync(file, "utf8"));
const last = topLevelStatements(program).slice(0, Number(n)).at(-1);
const prefix = program.sourceText.slice(0, last?.end ?? 0);

// Re-resolve names: a declaration in the omitted suffix can bind a prefix read.
const dir = mkdtempSync(join(tmpdir(), "lowering-prefix-"));
try {
  const source = join(dir, "prefix.mjs");
  writeFileSync(source, prefix);
  process.stdout.write(JSON.stringify(parseModule(source)));
} finally {
  rmSync(dir, { recursive: true, force: true });
}
