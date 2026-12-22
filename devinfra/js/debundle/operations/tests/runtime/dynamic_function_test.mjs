import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

function check(source, { refusal, error, global = true, compilation = global, flags: extra = [] } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "dynamic-function-"));
  const input = path.join(root, "entry.mjs");
  const moves = path.join(root, "moves.json");
  const out = path.join(root, "out");
  writeFileSync(input, "const compile = Function;\n" + source);
  writeFileSync(
    moves,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "compile.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["compile.mjs"] },
      },
    ])
  );
  const native = observeModule(input);
  assert.deepEqual(native, error ? { error, output: "" } : { exports: {}, output: "" });
  const flags = [...extra, "--host-promise", "ecmascript"];
  if (global) flags.push("--host-promise", "ecmascript-global");
  if (compilation) flags.push("--reference-string-compilation");
  const run = spawnSync(process.env.OPERATIONS, [...flags, input, moves, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, refusal ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), !refusal);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.referenceStringCompilation, compilation || undefined);
  if (refusal) {
    assert.equal(verdict.reference.end, "stopped");
    if (refusal instanceof RegExp) assert.match(verdict.reference.reason, refusal);
    else assert.equal(verdict.reference.reason, refusal);
    assert.equal(verdict.certificateStartup, undefined);
  } else {
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), native);
  }
}

test("a closed return body binds this at the call and creates a fresh function each time", () => {
  check(`
    const read = compile("return this");
    const other = new Function(" /*start*/ return /*gap*/ this; // end");
    const owner = { read };
    if (typeof read !== "function" || read === other || owner.read() !== owner) throw 1;
    if (read() !== globalThis || other().Object !== Object || read().Symbol !== Symbol) throw 2;
    if (compile("return false;")() || !compile("return true")() || compile("return null")() !== null) throw 3;
  `);
});

test("empty Function calls and construction through the original alias allocate fresh functions", () => {
  check(`
    const F = compile;
    if (F !== Function || F !== globalThis.Function) throw 1;
    const first = F("");
    const second = new F("");
    const third = new F("");
    if (first === second || second === third || first === F || typeof second !== "function") throw 2;
    const owner = { first };
    let effects = 0;
    if (owner.first(++effects) !== undefined || second(++effects) !== undefined || effects !== 2) throw 3;
  `);
});

const unsupported = "unimplemented host function %Function%";

const unsupportedConstructor = "unimplemented host constructor %Function%";

test("catching a denied empty compilation cannot authorize startup", () => {
  for (const [make, refusal] of [
    ['F((++effects, ""))', unsupported],
    ['new F((++effects, ""))', unsupportedConstructor],
  ]) {
    const source = `
      const F = compile;
      let effects = 0;
      let caught = false;
      try {
        const fn = ${make};
        if (fn(++effects) !== undefined) throw 1;
      } catch (error) {
        caught = error.name;
      }
    `;
    for (const strings of [false, true]) {
      const realm = createContext({}, { codeGeneration: { strings } });
      const result = runInContext(`const compile = Function; ${source} [caught, effects]`, realm);
      assert.deepEqual(Array.from(result), strings ? [false, 2] : ["EvalError", 1]);
    }
    const checked = source + "if (caught !== false || effects !== 2) throw 2;";
    check(checked);
    check(checked, { compilation: false, refusal });
  }
});

test("a replacement constructor runs its own code even without compilation permission", () => {
  check(
    `
    let F = compile;
    let effects = 0;
    F = function (body) {
      if (body !== "") throw 1;
      effects++;
      return () => 7;
    };
    const made = new F("");
    if (made() !== 7 || F("")() !== 7 || effects !== 2) throw 2;
  `,
    { compilation: false }
  );
});

test("an empty body still requires one primitive string", () => {
  for (const source of [
    "compile()",
    'compile(" ")',
    'compile("/* comment */")',
    'compile(";")',
    'compile("return;")',
  ]) {
    check(source, { refusal: unsupported });
  }
  check('new compile("x", "");', { refusal: unsupportedConstructor });
  check(
    `
    let calls = 0;
    const fn = new compile({ toString() { calls++; return ""; } });
    if (calls !== 1 || fn() !== undefined) throw 1;
  `,
    { refusal: unsupportedConstructor }
  );
  check(
    `
    let caught = false;
    try { compile({ toString() { throw 42; } }); }
    catch (error) { caught = error === 42; }
    if (!caught) throw 1;
  `,
    { refusal: unsupported }
  );
});

test("an empty function body does not supply source text for reflection", () => {
  for (const fn of ['compile("")', "function local() {}"]) {
    check(`const fn = ${fn}; Function.prototype.toString.call(fn);`, {
      refusal: "unimplemented host function %Function.prototype.toString%",
    });
  }
});

test("the accepted spelling selects the Function body but cannot grant compilation", () => {
  for (const trigger of ["original", "printed"]) {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "dynamic-display-"));
    const input = path.join(root, "entry.mjs");
    const control = path.join(root, "control.mjs");
    const log = path.join(root, "operations.json");
    const source = (name) => `
      function ${name}() {}
      const body = ${name}.name === "${trigger}" ? "return true" : "return false";
      if (Function(body)()) throw new TypeError("selected");
      export const result = ${name}.name;
    `;
    writeFileSync(input, source("original"));
    writeFileSync(control, source("printed"));
    writeFileSync(log, JSON.stringify([{ op: "rename", module: "entry.mjs", binding: "original", to: "printed" }]));
    const expected = observeModule(control);
    const throws = trigger === "printed";
    assert.equal(observeModule(input).error, throws ? undefined : "TypeError");
    assert.deepEqual(
      expected,
      throws ? { error: "TypeError", output: "" } : { exports: { result: "printed" }, output: "" }
    );
    for (const permitted of [false, true]) {
      const out = path.join(root, permitted ? "permitted" : "denied");
      const flags = [
        "--host-promise",
        "ecmascript",
        "--host-promise",
        "ecmascript-global",
        "--reference-error-realm",
        "node",
      ];
      if (permitted) flags.push("--reference-string-compilation");
      const run = spawnSync(process.env.OPERATIONS, [...flags, input, log, out], { encoding: "utf8" });
      const publish = permitted && !throws;
      assert.equal(run.status, publish ? 0 : 1, run.stdout + run.stderr);
      const verdict = JSON.parse(run.stdout);
      assert.equal(existsSync(out), publish);
      if (publish) {
        assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
        assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
      } else {
        assert.equal(verdict.certificateStartup, undefined);
        assert.equal(verdict.reference.end, permitted ? "threw" : "stopped");
        if (!permitted) assert.equal(verdict.reference.reason, unsupported);
      }
    }
  }
});

test("compilation needs the isolated global profile, and lookup still uses the actual callee", () => {
  check('compile("return this")();', { global: false, refusal: unsupported });
  check('compile("return this")();', { compilation: false, refusal: unsupported });
  check(`
    function use(Function) { return Function("return this")(); }
    const replacement = () => () => false;
    if (use(replacement) !== false || use(compile) !== globalThis) throw 1;
  `);
});

test("saving or rebinding the constructor cannot bypass compilation policy", () => {
  const source = `
    let make = globalThis.Function;
    const saved = make;
    make = () => () => false;
    if (make("return true")()) throw 1;
    if (!saved("return true")()) throw 2;
  `;
  check(source);
  check(source, { compilation: false, refusal: unsupported });
  check(source, { compilation: false, flags: ["--reference-error-realm", "node"], refusal: unsupported });
  check('const alias = compile; new alias("return true");', {
    compilation: false,
    refusal: unsupportedConstructor,
  });
  check('const fn = compile("return true"); Function.prototype.toString.call(fn);', {
    refusal: "unimplemented host function %Function.prototype.toString%",
  });
});

test("a nonempty function body must be one closed non-strict return statement", () => {
  for (const body of [
    'if (compile("return\\nthis")() !== undefined) throw 1;',
    'if (compile("return /*\\n*/ true")() !== undefined) throw 1;',
    "if (compile('\"use strict\"; return this;')() !== undefined) throw 1;",
    'if (compile("return /*\\u2028*/ this")() !== undefined) throw 1;',
    'if (compile("return // skip\\u2029true")() !== undefined) throw 1;',
    'if (compile("return this; throw 1")() !== globalThis) throw 1;',
    'if (compile("x", "return x")(2) !== 2) throw 1;',
    'if (compile("return this.Object")() !== Object) throw 1;',
  ]) {
    check(body, { refusal: unsupported });
  }
  check('compile("return this +");', { refusal: unsupported, error: "SyntaxError" });
  check('compile("#!ignored\\nreturn true");', { refusal: unsupported, error: "SyntaxError" });
  check('compile("retu\\\\u0072n this");', { refusal: unsupported, error: "SyntaxError" });
  check("compile({ toString() { throw new RangeError(); } });", { refusal: unsupported, error: "RangeError" });
});

test("the observed Symbol constructor is truthy in a global feature probe", () => {
  check(`
    const root = compile("return this")();
    function tag(ctor) { return ctor && ctor.toStringTag; }
    if (tag(root.Symbol) !== Symbol.toStringTag || tag(null) !== null) throw 1;
  `);
});

test("the Symbol prototype is stable through the global object", () => {
  check("Symbol.prototype.valueOf;", {
    global: false,
    refusal: /unsupported host reference .*Symbol.prototype.*valueOf/,
  });
  check(`
    const root = compile("return this")();
    const proto = root.Symbol && root.Symbol.prototype;
    if (!proto || proto !== Symbol.prototype || typeof proto.toString !== "function") throw 1;
    if (proto.valueOf !== Symbol.prototype.valueOf || proto.valueOf === proto.toString) throw 2;
  `);
});

test("observing a Symbol prototype method does not justify invoking or replacing it", () => {
  check("Symbol.prototype.valueOf();", {
    error: "TypeError",
    refusal: "unimplemented host function Symbol.prototype.valueOf",
  });
  check("Symbol.prototype.valueOf = () => 17;", {
    refusal: "an object is written to a property of host value %Symbol.prototype%",
  });
});

test("the bare realm supplies neither arbitrary globals nor native function source", () => {
  check('const root = compile("return this")(); if (root.optionalService !== undefined) throw 1;', {
    refusal: "unsupported host reference globalThis.optionalService",
  });
  check('if (typeof Function.prototype.toString.call(Object.prototype.hasOwnProperty) !== "string") throw 1;', {
    refusal: "unimplemented host function %Function.prototype.toString% (receiver Object.prototype.hasOwnProperty)",
  });
});

test("matching global identities do not establish permission to compile strings", () => {
  for (const strings of [false, true]) {
    const realm = createContext({}, { codeGeneration: { strings } });
    assert.equal(runInContext("globalThis.Function === Function && globalThis.Object === Object", realm), true);
    const compile = () => runInContext('Function("return this")() === globalThis', realm);
    if (strings) assert.equal(compile(), true);
    else assert.throws(compile, { name: "EvalError" });
  }
  check('compile("return true")();', { compilation: false, refusal: unsupported });
});

test("module bindings cannot capture global this or mask the realm's constructors", () => {
  check(`
    const globalThis = {};
    const Object = 1;
    const root = compile("return this")();
    if (root === globalThis || root.globalThis !== root || root.Object === Object || root.Function !== compile) throw 1;
  `);
});

test("conversion of a non-string source can run code before parsing", () => {
  check(
    `
    let calls = 0;
    const fn = compile({ toString() { calls++; return "return true"; } });
    if (calls !== 1 || !fn()) throw 1;
  `,
    { refusal: unsupported }
  );
});

test("an alternate new target can change the returned function's prototype", () => {
  check(
    `
    class Alternate extends Function {}
    const fn = new Alternate("return true");
    if (Object.getPrototypeOf(fn) !== Alternate.prototype || !fn()) throw 1;
  `,
    { refusal: "host constructor capability" }
  );
});

test("indirect mutations of the global constructor cannot use the original identity", () => {
  for (const patch of [
    "alias.Function = replacement;",
    "Object.assign(alias, { Function: replacement });",
    'Object.defineProperty(alias, "Function", { value: replacement });',
  ]) {
    check(
      `
      const root = compile("return this")();
      function change(target) {
        const alias = target;
        const replacement = () => () => false;
        ${patch}
      }
      change(root);
      if (Function("return true")() !== false) throw 1;
    `,
      { refusal: /host|opaque/ }
    );
  }
});
