import assert from "node:assert/strict";
import * as fs from "node:fs";
import { join } from "node:path";
import { publishFile } from "./output_writer.js";

const dir = fs.mkdtempSync(join(process.env.TEST_TMPDIR, "outputs-"));
const root = join(dir, "test-outputs");
const source = join(dir, "dialog.png");
fs.writeFileSync(source, "original");
const identity = { caseId: "dialog/猫", role: "screenshot" };
const output = publishFile(dir, { ...identity, source });
// Same Unicode identity as test_output_protocol.py.
const key = "c147a91f97375f27e4c9142e8b227905e7d1411e575287e43d74539423bff82f";
const path = `files/${key}.png`;
assert.equal(output, join(root, path));
assert.deepEqual(JSON.parse(fs.readFileSync(join(root, "records", key + ".json"), "utf8")), {
  schema: "ducktape.test-output.v1",
  case_id: identity.caseId,
  checkpoint: null,
  role: identity.role,
  path,
});

const other = join(dir, "other.tar.gz");
fs.writeFileSync(other, "second");
assert.throws(() => publishFile(dir, { ...identity, source: other }), { code: "EEXIST" });
assert.deepEqual(fs.readdirSync(join(root, "files")), [key + ".png"]);
assert.equal(fs.readFileSync(output, "utf8"), "original");
assert.match(publishFile(dir, { ...identity, source: other, checkpoint: "expanded" }), /\.tar\.gz$/);
