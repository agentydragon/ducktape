import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

function fixture(label, source, owners) {
  const dir = path.join(process.env.TEST_TMPDIR, label);
  const modules = path.join(dir, "modules");
  mkdirSync(modules, { recursive: true });
  function write(name, text) {
    const file = path.join(dir, name);
    writeFileSync(file, text);
    return file;
  }
  const entry = write("entry.mjs", source);
  for (const [owner, spec] of Object.entries(owners)) write(`modules/${owner}.yaml`, spec);
  const deployment = write("deployment.json", JSON.stringify({ version: 1, profile: "standalone-ecmascript" }));
  function run(name, expected, flags = [], requests = "") {
    const config = write(
      "config.yaml",
      `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [${Object.keys(owners).join(", ")}]}
${requests}
`
    );
    const out = path.join(dir, name);
    const result = spawnSync(
      process.env.OPERATIONS,
      [
        "--deployment",
        deployment,
        "--lower-all",
        ...flags,
        "--spec-config",
        config,
        "--modules-root",
        modules,
        "--chunk",
        "main=entry.mjs",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    assert.equal(result.status, expected, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.mode, "certified-startup");
    if (expected === 1) {
      assert.equal(verdict.status, "rejected");
      assert.equal(existsSync(out), false);
      assert.equal(verdict.certificateStartup, undefined);
    } else {
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    }
    return { verdict, out };
  }
  return { entry, run };
}

test("standalone selectors keep both duplicate claims refused, and publish the surviving alias", async () => {
  const { run } = fixture(
    "claims",
    `const a = 3;
    const b = 4;
    function render() {return a + b;}
    export {render as read};`,
    {
      values: `members:
  - name: number
    selector: {binding: {name: a, kind: variable_declarator}}
  - name: number
    selector: {binding: {name: b, kind: variable_declarator}}
`,
      api: `members:
  - name: display
    selector: {binding: {name: render, kind: function_declaration}}
`,
    }
  );
  async function check(label, status, flags, name) {
    const { out, verdict } = run(label, status, flags);
    const { read } = await import(pathToFileURL(path.join(out, "entry.mjs")).href);
    assert.equal(read(), 7);
    assert.equal(read.name, name);
    return verdict;
  }
  const { verdict: strict } = run("strict", 1, ["--renames=on"]);
  assert.match(strict.reason, /number/);
  await check("disabled", 0, ["--renames=off"], "render");
  const partial = await check("partial", 2, ["--keep-going", "--renames=on"], "display");
  assert.deepEqual(
    partial.refused.map((r) => r.request.binding),
    ["a", "b"]
  );
  assert.deepEqual(
    partial.renames.map((r) => r.binding),
    ["render"]
  );
});

test("two public names follow a captured write, but the startup snapshot cannot precede it", async () => {
  const { entry, run } = fixture(
    "live",
    `let balance = 2;
    const credit = amount => { balance += amount; };
    const posted = credit(3);
    const snapshot = balance;
    export { balance as total, balance as available, credit, snapshot };`,
    {
      state: `members:
  - selector: {binding: {name: balance, kind: variable_declarator}}
  - selector: {binding: {name: credit, kind: variable_declarator}}
`,
      post: `members:
  - selector: {binding: {name: posted, kind: variable_declarator}}
`,
      report: `members:
  - selector: {binding: {name: snapshot, kind: variable_declarator}}
`,
    }
  );
  const { out, verdict } = run(
    "ordered",
    0,
    [],
    "chunk_imports: {main: [{module: state}, {module: post}, {module: report}]}"
  );
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/post.mjs", "main/report.mjs", "main/state.mjs"]);

  // Calls after startup exercise the public entry independently of the startup certificate.
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.deepEqual(Object.keys(api), ["available", "credit", "snapshot", "total"]);
    assert.equal(api.total, 5);
    api.credit(4);
    assert.equal(api.available, 9);
    api.credit(1);
    assert.equal(api.total, 10);
    assert.equal(api.snapshot, 5);
  }
  const early = run("early", 1, [], "chunk_imports: {main: [{module: state}, {module: report}, {module: post}]}");
  assert.ok(early.verdict.refusal.scheduleFailure);
});
