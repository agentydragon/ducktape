import assert from "node:assert/strict";
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { strictRefusal, certifyStartup } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/retained_alias");

function stage(propagate = false) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "retained-alias-"));
  cpSync(fixture, root, { recursive: true });
  const host = path.join(root, "host.mjs");
  if (propagate) writeFileSync(host, readFileSync(host, "utf8").replace("propagate: false", "propagate: true"));
  return stageExistingSelectorSpec(
    path.join(root, "entry.mjs"),
    [
      { id: "state", members: ["live", "setLive"] },
      { id: "writer", members: ["write", { name: "receive", readableName: "deliver" }], imports: ["state"] },
    ],
    {
      flags: ["--renames=on"],
      inputFiles: ["entry.mjs", "host.mjs"],
      chunkImports: ["host", "state", "writer"],
      sourceChunks: [{ id: "host", file: "host.mjs" }],
    }
  );
}

test("a renamed callback keeps the mutable export live for later host calls", async () => {
  const staged = stage();
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(
    verdict.renames.map(({ binding, to }) => [binding, to]),
    [["receive", "deliver"]]
  );
  const api = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  const { host } = await import(pathToFileURL(path.join(staged.out, "host.mjs")));
  assert.deepEqual(host.events, ["begin", "register", "delivery", "confirm"]);
  assert.equal(host.retained.name, "deliver");
  assert.deepEqual([api.marker, api.result, api.current], [true, true, true]);
  assert.equal(host.retained(false), false);
  assert.equal(api.current, false);
});

test("propagating the callback failure prevents publication", () => {
  const staged = stage(true);
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.reference.end, "threw");
  assert.equal(existsSync(staged.out), false);
});
