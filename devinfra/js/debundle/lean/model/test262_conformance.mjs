import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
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
  if (cause !== undefined) error.cause = cause;
  return error;
}

export function harnessError(file, phase, cause) {
  return comparisonError(file, "harness error", `${phase} failed: ${describeError(cause)}`, cause);
}

export function assertCoreJSResult(file, result) {
  if (result.end === "unknown") {
    throw comparisonError(file, "unsupported", `CoreJS stopped: ${result.detail}`);
  }
  if (result.world !== "") {
    throw comparisonError(file, "unsupported", `CoreJS made an unrecorded host call: ${result.world}`);
  }
  if (result.end !== "normal") {
    throw comparisonError(
      file,
      "genuine mismatch",
      `Node controls passed, but CoreJS ended ${result.end}: ${result.detail}`
    );
  }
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
  try {
    return JSON.parse(stdout);
  } catch (error) {
    throw harnessError(file, `${phase} output was not JSON`, error);
  }
}

export function runTest262Conformance(expectedFiles) {
  const files = process.argv.slice(2);
  try {
    assert.deepEqual(files.map((file) => path.basename(file)).sort(), [...expectedFiles].sort());
  } catch (error) {
    throw harnessError("<selected files>", "case argument validation", error);
  }

  const tmpdir = process.env.TEST_TMPDIR;
  if (!tmpdir) {
    throw comparisonError("<test harness>", "harness error", "TEST_TMPDIR is missing");
  }
  for (const file of files) {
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
        throw harnessError(file, `Node ${mode} reference control`, error);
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
    const result = runJsonTool(file, "CoreJS runner", process.env.TEST262_COREJS, ["--ast-ecmascript", ast]);
    assertCoreJSResult(file, result);
  }
}
