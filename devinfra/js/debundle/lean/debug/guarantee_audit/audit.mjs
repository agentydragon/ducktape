// For each fixture: the CLI verdict, the CoreJS run endings of the original and
// the split (`probe`), and the real Node output of both.
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync } from "node:fs";
import path from "node:path";

const fixtures = path.join(import.meta.dirname, "fixtures");
const run = (cmd, args) => spawnSync(cmd, args, { encoding: "utf8", maxBuffer: 1 << 28 });
const node = (file) => {
  const r = run(process.execPath, [file]);
  return { status: r.status, stdout: r.stdout, stderr: r.stderr.split("\n").find((l) => /Error/.test(l)) };
};
const probe = (file) => {
  const r = run(process.env.PROBE, [file]);
  return r.status === 0 ? JSON.parse(r.stdout) : { error: r.stderr || r.stdout };
};

for (const name of readdirSync(fixtures).toSorted()) {
  const dir = path.join(fixtures, name);
  const entry = path.join(dir, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, `${name}-`)), "out");
  const cli = run(process.env.OPERATIONS, ["--placement-only", entry, path.join(dir, "operations.json"), out]);
  const verdict = JSON.parse(cli.stdout);
  const report = { fixture: name, exit: cli.status, verdict, original: { node: node(entry), probe: probe(entry) } };
  if (cli.status !== 0) report.stderr = cli.stderr.slice(0, 2000);
  if (cli.status === 0) {
    const split = path.join(out, "entry.mjs");
    report.split = { node: node(split), probe: probe(split) };
  }
  console.log(JSON.stringify(report, null, 1));
}
