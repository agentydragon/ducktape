import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { certifyEquivalence, debundle, strictRefusal } from "../../check_move.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const base = { root_url: "/$app/root/" };

function stage(source, members, layout = {}, files = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "base-url-"));
  const entry = path.join(root, "entry.mjs");
  writeFileSync(entry, source);
  for (const [name, text] of Object.entries(files)) writeFileSync(path.join(root, name), text);
  const target = (layout.target ?? "moved.mjs").replace(/\.mjs$/, "");
  const host = Object.hasOwn(layout, "host") ? layout.host : base;
  const fileChunkId = (name) => layout.fileChunkIds?.[name] ?? name.replace(/[^a-zA-Z0-9_-]/g, "_");
  const entryFiles = layout.entryFiles ?? Object.keys(files);
  const chunkFiles = layout.chunkFiles ?? Object.keys(files);
  const fileChunks = chunkFiles.map((file) => ({
    id: fileChunkId(file),
    file,
    roots: [],
    importOrder: [],
    imports: (layout.fileImports?.[file] ?? []).map((dependency) => ({ chunk: fileChunkId(dependency) })),
  }));
  const authored = writePublicationSpec(root, {
    host,
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: layout.importOrder ?? [target],
        imports: layout.entryImports ?? [
          ...entryFiles.map((file) => ({ chunk: fileChunkId(file) })),
          moduleImport(target),
        ],
      },
      ...fileChunks,
    ],
    modules: [
      { name: target, members, sourceMatches: layout.sourceMatches ?? [], imports: layout.moduleImports ?? [] },
    ],
  });
  return { root, config: authored.config, entry, target, out: path.join(root, "out"), args: authored.args };
}

test("read absolute requests below the root URL as requests for graph files", () => {
  const middle = 'import { leaf } from "/$app/root/leaf.mjs"; export { leaf };\n';
  const { entry, args, out } = stage(
    `import { leaf } from "/$app/root/middle.mjs";
    function read() { return leaf; }
    export const seen = read();`,
    ["read"],
    {
      target: "lib/moved.mjs",
      entryFiles: ["middle.mjs"],
      fileImports: { "middle.mjs": ["leaf.mjs"] },
      moduleImports: [{ chunk: "middle_mjs" }],
    },
    { "middle.mjs": middle, "leaf.mjs": "const leaf = 7; export { leaf };\n" }
  );
  const verdict = certifyEquivalence(args(out));
  assert.equal(verdict.rootUrl, "/$app/root/");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "leaf.mjs", "main/lib/moved.mjs", "middle.mjs"]);
  assert.match(readFileSync(path.join(out, "main/lib/moved.mjs"), "utf8"), /from "\.\.\/\.\.\/middle\.mjs"/);
  assert.equal(readFileSync(path.join(out, "middle.mjs"), "utf8"), middle);
});

test("refuse an effect moved ahead of a file requested by its absolute path", () => {
  const { args, out } = stage(
    'import "/$app/root/first.mjs"; globalThis.effect = 1;',
    [],
    {
      sourceMatches: [{ match: "globalThis.effect = 1;", claim_statement: true }],
      entryImports: [moduleImport("moved"), { chunk: "first_mjs" }],
    },
    { "first.mjs": "globalThis.hook?.();\n" }
  );
  assert.match(certifyEquivalence(args(out), 1).reason, /may change places/);
});

for (const [name, host, request] of [
  ["no root URL is given", undefined, "/$app/root/leaf.mjs"],
  ["the request is outside the root URL", base, "/$other/leaf.mjs"],
  ["the request leaves the root URL", base, "/$app/root/../leaf.mjs"],
]) {
  test(`refuse an absolute request when ${name}`, () => {
    const { args, out } = stage(`import "${request}"; const a = 1; export { a };`, ["a"], { host }, { "leaf.mjs": "" });
    strictRefusal(args(out));
    assert.equal(existsSync(out), false);
  });
}

test("move an absolute import() below the root URL to another directory", async () => {
  const { entry, args, out } = stage(
    `const load = () => import("/$app/root/lazy.mjs");
    const elsewhere = () => import("/$other/lazy.mjs");
    export { load, elsewhere };`,
    ["load"],
    { target: "lib/moved.mjs" }
  );
  certifyEquivalence(args(out));
  writeFileSync(path.join(out, "lazy.mjs"), "export const value = 7;\n");
  const { load } = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.equal((await load()).value, 7);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\("\/\$other\/lazy\.mjs"\)/);
});

for (const [name, host, request] of [
  ["without a root URL", undefined, "/$app/root/lazy.mjs"],
  ["outside the root URL", base, "/$other/lazy.mjs"],
]) {
  test(`keep an absolute import() ${name} in its module`, () => {
    const { args, out } = stage(`const load = () => import("${request}"); export { load };`, ["load"], {
      target: "lib/moved.mjs",
      host,
    });
    const verdict = certifyEquivalence(args(out), 1);
    assert.match(verdict.reason, /uses import\(\) or import\.meta and must stay/);
  });
}

for (const [request, status] of [
  ["file:///$app/root/main/lazy.mjs", 1],
  ["FILE://localhost/$app/root/main/%6Cazy.mjs?q#f", 1],
  ["file:/$app/root/main/lazy.mjs", 1],
  ["file://%6Cocalhost/$app/root/main/lazy.mjs", 1],
  ["file:$app/root/main/lazy.mjs", 1],
  ["file:lazy.mjs", 0],
  ["file:./lazy.mjs", 0],
  ["file:///$app/other/lazy.mjs", 0],
]) {
  test('reserve the path of import("' + request + '") under the served root', () => {
    const { args, out } = stage(
      "function load() { return import(" + JSON.stringify(request) + "); } const a = 1; export { load, a };",
      ["a"],
      { target: "lazy.mjs" }
    );
    const verdict = certifyEquivalence(args(out), status);
    if (status === 1) assert.match(verdict.reason, /is requested by import\(\)/);
  });
}

test("refuse a new module at a path that an absolute import() requests", () => {
  for (const [target, status] of [
    ["lazy.mjs", 1],
    ["other.mjs", 0],
  ]) {
    const { args, out } = stage(
      'function load() { return import("/$app/root/main/lazy.mjs"); } const a = 1; export { load, a };',
      ["a"],
      { target }
    );
    const verdict = certifyEquivalence(args(out), status);
    if (status === 1) assert.match(verdict.reason, /`main\/lazy\.mjs` is requested by import\(\)/);
  }
});

const app = { root_url: "/app/" };

for (const [provider, used] of [
  ["/* /app/ */", false],
  ['import "/a\\x70p/new.mjs";', true],
  ['export const load = () => import("/a\\x70p/new.mjs");', true],
  ['export const load = () => import("./new.mjs");', false],
  ['export const load = () => import("file:///a%70p/new.mjs");', true],
  ['export function load() { return import.meta.require("/a\\x70p/new.mjs"); }', true],
]) {
  test(`report root_url resolution with and without a stand-in: ${provider}`, () => {
    const { args, out } = stage(
      'import "./provider.mjs"; export const a = 1;',
      ["a"],
      {
        host: app,
        entryFiles: ["provider.mjs"],
        chunkFiles: provider.startsWith("import ") ? ["provider.mjs", "new.mjs"] : ["provider.mjs"],
        fileImports: provider.startsWith("import ") ? { "provider.mjs": ["new.mjs"] } : {},
      },
      { "provider.mjs": provider, "new.mjs": "" }
    );
    for (const flags of [[], ["--placement-only"]]) {
      const { hostEntries, warnings = [] } = debundle([...flags, ...args(out + flags.length)]);
      assert.deepEqual(hostEntries, [{ key: "root_url", entry: "/app/", used }]);
      assert.equal(
        warnings.some(({ kind }) => kind === "host_lines_unused"),
        !used
      );
    }
  });
}

for (const [request, host, status, target = "part.mjs"] of [
  ['import("//localhost/app/main/new.mjs")', app, 1, "new.mjs"],
  ['import("///app/main/new.mjs")', app, 1, "new.mjs"],
  ['import("//app/new.mjs")', app, 0, "new.mjs"],
  ['import("file:///app/main/part.mjs")', app, 1],
  ['import("FILE://%6Cocalhost/app/main/p%61rt.mjs?q#f")', app, 1],
  ['import("file:app/main/part.mjs")', app, 1],
  ['import("file:///app2/part.mjs")', app, 0],
  ['import("file:///app/other.mjs")', app, 0],
  ['import.meta.require("/app/main/part.mjs")', app, 1],
  ['import.meta.require("/app2/part.mjs")', app, 0],
  ['import.meta.require("/app/other.mjs")', app, 0],
]) {
  test(`preview and startup agree on an untouched dependency's ${request}`, () => {
    const { args, out } = stage(
      'import "./provider.mjs"; export const a = 1;',
      ["a"],
      { target, host, entryFiles: ["provider.mjs"] },
      { "provider.mjs": `export function load() { return ${request}; }` }
    );
    for (const [mode, flags] of [
      ["certified_startup", []],
      ["placement_only", ["--placement-only"]],
    ]) {
      const dir = out + "-" + mode;
      const verdict = debundle([...flags, ...args(dir)], status);
      assert.equal(verdict.mode, mode);
      if (status === 1) {
        assert.ok(verdict.reason.includes(`\`main/${target}\` is requested by import()`), verdict.reason);
        assert.equal(existsSync(dir), false);
      } else {
        assert.equal(verdict.guarantee, "all_outcomes");
        const targetFile = target.endsWith(".mjs") ? target : `${target}.mjs`;
        assert.ok(existsSync(path.join(dir, "main", targetFile)));
      }
    }
  });
}

test("a YAML comment cannot hide a requested target after an apostrophe in the root URL", () => {
  const { root, config, args, out } = stage(
    `function load() { return import("/team's/app/main/new.mjs"); } const a = 1; export { load, a };`,
    ["a"],
    { target: "new.mjs", host: undefined }
  );
  const configText = readFileSync(config, "utf8").replace(
    /^chunks:$/m,
    "host:\n  root_url: /team's/app/ # docs/\nchunks:"
  );
  writeFileSync(config, configText);
  const verdict = certifyEquivalence(args(out), 1);
  assert.equal(verdict.rootUrl, "/team's/app/");
  assert.match(verdict.reason, /`main\/new\.mjs` is requested by import\(\)/);
});

for (const [request, host, status] of [
  ["../app/main/new.mjs", app, 1],
  ["/app/../app/main/new.mjs", app, 1],
  ["/other/../app/main/new.mjs", app, 1],
  ["../../../app/main/n%65w.mjs?x#y", app, 1],
  ["../other/new.mjs", app, 0],
  ["/app/../other/new.mjs", app, 0],
  ["//app/new.mjs", app, 0],
  ["../app/main/new.mjs", undefined, 0],
  ["/app/../app/main/new.mjs", undefined, 0],
]) {
  test(`check new.mjs against import("${request}") ${host ? "under /app/" : "without a root URL"}`, () => {
    const { args, out } = stage(
      `function load() { return import("${request}"); } const a = 1; export { load, a };`,
      ["a"],
      { target: "new.mjs", host }
    );
    const verdict = certifyEquivalence(args(out), status);
    if (status === 1) {
      assert.match(verdict.reason, /`main\/new\.mjs` is requested by import\(\)/);
      assert.equal(existsSync(out), false);
    }
  });
}
