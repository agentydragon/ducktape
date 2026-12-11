import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { SourceTextModule, SyntheticModule } from "node:vm";
import { acorn } from "../../frontend/parser.mjs";

const original = process.env.BUNDLE.split(" ").find((name) => name.endsWith("/bundle"));
const candidate = process.env.CANDIDATE;
const entry = "main.js";
const owner = "main/vendor/jotai/esm/vanilla.mjs";
const url = (file) => new URL(file, "https://example.org/").href;

function moduleAt(root, file) {
  const source = readFileSync(path.join(root, file), "utf8");
  return { source, ast: acorn.parse(source, { sourceType: "module", ecmaVersion: "latest" }) };
}

function nativeAtom(root, file, counter, fn) {
  const { source, ast } = moduleAt(root, file);
  const declaration = ast.body.find((n) => n.declarations?.some((d) => d.id.name === counter));
  const factory = ast.body.find((n) => n.type === "FunctionDeclaration" && n.id.name === fn);
  assert.equal(declaration.declarations.length, 1);
  return [declaration, factory].map((n) => source.slice(n.start, n.end)).join("\n") + `\nexport default ${fn};`;
}

async function atomLabel(code, referrer, modeAt) {
  const mod = new SourceTextModule(code, {
    identifier: url(referrer),
    initializeImportMeta(meta, self) {
      meta.env = { MODE: modeAt(self.identifier) };
    },
  });
  await mod.link(() => assert.fail("Unexpected dependency"));
  await mod.evaluate();
  const atom = mod.namespace.default(() => 0);
  atom.debugLabel = "canvas";
  return String(atom);
}

const before = nativeAtom(original, entry, "J9", "wt");
const after = nativeAtom(candidate, owner, "keyCount", "atom");
const byReferrer = (id) => (id === url(entry) ? "production" : "development");
assert.equal(await atomLabel(before, entry, byReferrer), "atom1");
assert.equal(await atomLabel(after, owner, byReferrer), "atom1:canvas");
assert.equal(await atomLabel(before, entry, () => "development"), "atom1:canvas");
assert.equal(await atomLabel(after, owner, () => "development"), "atom1:canvas");

const packageName = "@excalidraw/mermaid-to-excalidraw";
function bareRequests(root, file) {
  const { source, ast } = moduleAt(root, file);
  const requests = [];
  function visit(node) {
    if (!node || typeof node !== "object") return;
    if (node.type === "ImportExpression" && node.source.value === packageName) {
      requests.push(source.slice(node.start, node.end));
    }
    for (const child of Object.values(node)) visit(child);
  }
  visit(ast);
  return requests;
}

async function importFrom(request, file, resolvePackage) {
  const mod = new SourceTextModule(`export default () => ${request};`, {
    identifier: url(file),
    async importModuleDynamically(specifier, referrer) {
      assert.equal(specifier, packageName);
      const resolution = resolvePackage(referrer.identifier);
      const target = new SyntheticModule(["default"], function () {
        this.setExport("default", resolution);
      });
      await target.link(() => assert.fail("Unexpected dependency"));
      await target.evaluate();
      return target;
    },
  });
  await mod.link(() => assert.fail("Unexpected static dependency"));
  await mod.evaluate();
  return (await mod.namespace.default()).default;
}

const requests = bareRequests(original, entry);
assert.equal(requests.length, 2);
const phases = ["main/__startup/phase_1376.mjs", "main/__startup/phase_1552.mjs"];
for (const [i, file] of phases.entries()) {
  const moved = bareRequests(candidate, file);
  assert.deepEqual(moved, [requests[i]]);
  const scoped = (id) => (id === url(entry) ? "entry module" : "phase module");
  assert.equal(await importFrom(requests[i], entry, scoped), "entry module");
  assert.equal(await importFrom(moved[0], file, scoped), "phase module");
}
