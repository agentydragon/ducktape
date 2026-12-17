import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { appendFileSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

export const harness = `
function Test262Error() {}
function assert(condition, message) {
  if (condition === true) return;
  throw message;
}
assert.sameValue = function(left, right, message) {
  if (left === right ? left !== 0 || 1 / left === 1 / right : left !== left && right !== right) return;
  throw message;
};
assert.throws = function(expected, thunk) {
  if (typeof thunk !== "function") throw "expected a function";
  try {
    thunk();
  } catch (error) {
    if (error !== null && typeof error === "object" && error.constructor === expected) return;
    throw error;
  }
  throw "expected an exception";
};`;

function describeError(error) {
  if (error !== null && typeof error === "object") {
    const name = typeof error.name === "string" ? error.name : "Error";
    const message = typeof error.message === "string" ? error.message : String(error);
    return `${name}: ${message}`;
  }
  return String(error);
}

function comparisonError(file, category, detail, cause) {
  const error = new Error(`${file}: ${category}: ${detail}`);
  error.category = category;
  if (cause !== undefined) error.cause = cause;
  return error;
}

function harnessError(file, phase, cause) {
  return comparisonError(file, "harness error", `${phase} failed: ${describeError(cause)}`, cause);
}

// These scripts have one entry and no recording. Run.lean reports pending jobs
// only for normal, throw and unknown. A successful run must drain the queue.
function validReply(result) {
  const strings = (xs) => Array.isArray(xs) && xs.every((x) => typeof x === "string");
  const nat = (n) => Number.isSafeInteger(n) && n >= 0;
  if (
    !result ||
    typeof result.detail !== "string" ||
    typeof result.world !== "string" ||
    !strings(result.out) ||
    !Array.isArray(result.order) ||
    !nat(result.region) ||
    !nat(result.handed) ||
    result.left !== 0 ||
    result.hostLeft !== 0
  ) {
    return false;
  }
  if (result.end === "malformed") return result.order.length === 0 && result.pendingJobs === null;
  if (result.order.length !== 1 || result.order[0] !== "main") return false;
  switch (result.end) {
    case "normal":
      return result.pendingJobs === 0 && result.detail === "";
    case "throw":
    case "unknown":
      return nat(result.pendingJobs);
    case "fuel":
    case "violated":
      return result.pendingJobs === null;
    default:
      return false;
  }
}

function coreJSFailure(file, result) {
  if (!validReply(result)) {
    return comparisonError(file, "harness error", `invalid CoreJS reply: ${JSON.stringify(result)}`);
  }
  if (result.world !== "") {
    return comparisonError(file, "unsupported", `CoreJS made an unrecorded host call: ${result.world}`);
  }
  switch (result.end) {
    case "normal":
      return;
    case "fuel":
      return comparisonError(file, "execution budget", "CoreJS exhausted its fuel");
    case "violated":
      return comparisonError(file, "violated premise", result.detail);
    case "malformed":
      return comparisonError(file, "unsupported", `CoreJS rejected the AST: ${result.detail}`);
    case "unknown":
      return comparisonError(file, "unsupported", `CoreJS stopped: ${result.detail}`);
    case "throw":
      return comparisonError(
        file,
        "genuine mismatch",
        `Node controls passed, but CoreJS ended throw: ${result.detail}`
      );
  }
}

export function assertCoreJSResult(file, result) {
  const failure = coreJSFailure(file, result);
  if (failure) throw failure;
}

export function runJsonTool(file, phase, executable, args, { parser = false } = {}) {
  let stdout;
  try {
    stdout = execFileSync(executable, args, { encoding: "utf8" });
  } catch (error) {
    if (parser && error.status === 1 && error.stderr?.startsWith("native-js: source rejected: ")) {
      throw comparisonError(
        file,
        "unsupported",
        `${phase} rejected the selected source: ${describeError(error)}`,
        error
      );
    }
    throw harnessError(file, phase, error);
  }
  let output;
  try {
    output = JSON.parse(stdout);
  } catch (error) {
    throw harnessError(file, `${phase} output was not JSON`, error);
  }
  if (parser && (output?.type !== "Program" || !Array.isArray(output.body))) {
    throw comparisonError(file, "harness error", `${phase} did not return an ESTree Program`);
  }
  return output;
}

export function inventory(suite, results) {
  const rows = JSON.parse(readFileSync(process.env.TEST262_MANIFEST, "utf8"));
  const byId = new Map();
  for (const row of rows) {
    const { id } = row;
    assert(id.startsWith("test/") && path.normalize(id) === id && id.endsWith(".js"), `invalid Test262 ID: ${id}`);
    assert(!byId.has(id), `duplicate Test262 ID: ${id}`);
    byId.set(id, row);
  }
  // Only the query supplies reports. The runner always executes the pinned inputs.
  if (results !== undefined) {
    for (const row of rows) row.observed = null;
    for (const line of readFileSync(results, "utf8").split("\n").filter(Boolean)) {
      const record = JSON.parse(line);
      assert(record && typeof record === "object" && !Array.isArray(record), "invalid Test262 record");
      const { id, suite: owner, ...observed } = record;
      const row = byId.get(id);
      assert(row && row.suite === owner, `unexpected Test262 result: ${owner}/${id}`);
      assert(row.observed === null, `duplicate Test262 result: ${id}`);
      if (observed.result !== undefined) {
        const outcome = coreJSFailure(id, observed.result)?.category ?? "pass";
        assert.equal(observed.outcome, outcome, `inconsistent Test262 outcome: ${id}`);
      } else {
        // Parser refusals and broken controls can fail before CoreJS replies.
        assert(["unsupported", "harness error"].includes(observed.outcome), `missing CoreJS reply: ${id}`);
      }
      assert(
        observed.outcome === "pass"
          ? observed.error === undefined
          : typeof observed.error === "string" && observed.error.length > 0,
        `invalid Test262 diagnostic: ${id}`
      );
      row.observed = observed;
    }
  }
  const selected = suite === undefined ? rows : rows.filter((row) => row.suite === suite);
  assert(selected.length > 0, `empty or unknown Test262 suite: ${suite}`);
  return selected;
}

function checkedCases(suite, files) {
  try {
    assert(suite, "missing Test262 suite");
    const root = path.dirname(path.dirname(process.env.TEST262_STA));
    const ids = files.map((file) => path.relative(root, file));
    assert.deepEqual(
      [...ids].sort(),
      inventory(suite)
        .map(({ id }) => id)
        .sort()
    );
    return ids;
  } catch (error) {
    throw harnessError("<selected files>", "case argument validation", error);
  }
}

function runCase(file, tmpdir) {
  let source;
  try {
    source = readFileSync(file, "utf8");
  } catch (error) {
    throw harnessError(file, "read Test262 source", error);
  }
  for (const directive of ["", '"use strict";']) {
    try {
      vm.runInNewContext(`${directive}\n${harness}\n${source}`, {}, { filename: file });
    } catch (error) {
      const mode = directive === "" ? "sloppy" : "strict";
      // The next script runs in a fresh realm with independent controls.
      const failure = harnessError(file, `Node ${mode} reference control`, error);
      failure.caseLocal = true;
      throw failure;
    }
  }
  const input = path.join(tmpdir, `test262-${path.basename(file)}`);
  try {
    writeFileSync(input, `"use strict";\n${harness}\n${source}`);
  } catch (error) {
    throw harnessError(file, "write parser input", error);
  }
  const program = runJsonTool(file, "Lean parser", process.env.TEST262_NATIVE_JS, ["parse", input], {
    parser: true,
  });
  const ast = path.join(tmpdir, `${path.basename(input)}.jsonl`);
  try {
    writeFileSync(ast, `${JSON.stringify(program)}\n`);
  } catch (error) {
    throw harnessError(file, "write parsed AST", error);
  }
  return runJsonTool(file, "CoreJS runner", process.env.TEST262_COREJS, ["--ast-ecmascript", ast]);
}

export function runTest262Conformance(suite, files) {
  const ids = checkedCases(suite, files);
  const tmpdir = process.env.TEST_TMPDIR;
  if (!tmpdir) {
    throw comparisonError("<test harness>", "harness error", "TEST_TMPDIR is missing");
  }
  const report = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "test262.jsonl");
  const failures = [];
  for (const [index, file] of files.entries()) {
    const row = { suite, id: ids[index] };
    try {
      row.result = runCase(file, tmpdir);
      assertCoreJSResult(row.id, row.result);
      row.outcome = "pass";
    } catch (error) {
      row.outcome = error.category ?? "harness error";
      row.error = error.message;
      if (row.outcome === "harness error" && !error.caseLocal) throw error;
      failures.push(error);
    } finally {
      appendFileSync(report, JSON.stringify(row) + "\n");
    }
  }
  if (failures.length === 1) throw failures[0];
  if (failures.length > 1) {
    throw new AggregateError(failures, `${failures.length} Test262 cases failed in ${suite}`);
  }
}
