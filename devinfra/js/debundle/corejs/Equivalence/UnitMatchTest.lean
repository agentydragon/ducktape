module

import CoreJS.Equivalence.UnitMatch
import CoreJS.Machine.Job
import CoreJS.Modules.LinkedInput
import ESTree.Decode
import NativeJS.Input

public section

open CoreJS CoreJS.LinkedBehavior

private abbrev W := World.probe

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def parse (source : String) : Except String Program := do
  LinkedInput.decodeSingletonSource (← NativeJS.resolveSource source).program "main"

private def how : Res W Unit → String
  | .ok .. => "ok"
  | .throw (.error _ message) _ => s!"throw {message}"
  | .throw (.num n) _ => s!"throw {n}"
  | .throw .. => "throw"
  | .unknown why _ => s!"unknown {why}"
  | .fuel => "fuel"
  | .violated _ => "violated"

private def final : Res W Unit → Option (State W)
  | .ok _ s | .throw _ s | .unknown _ s => some s
  | .fuel | .violated _ => none

/-- `unitsOf` drops the bindings that `Stmt.free` misses. Run the program with those rows and with the whole scope of
each module: a name that `Stmt.free` forgets is unbound in the first run only. -/
private def sameWithWholeScope (source : String) (program : Program) : IO Unit := do
  let start := initialState W program.regions
  let .ok linked s := link program (start default) | throw (IO.userError s!"does not link: {source}")
  let whole := linked.flatMap fun (m, env) => m.body.map fun (id, stmt) => (id, stmt, env)
  let run := fun units => (Machine.runUnits 400 units *> Machine.drainJobs 400 400) s
  let kept := run (unitsOf linked)
  let full := run whole
  require (how full == "ok" || (how full).startsWith "throw 7") s!"the program must run: {how full}: {source}"
  require (how kept == how full) s!"the kept bindings change the outcome to {how kept}: {source}"
  let (some k, some f) := (final kept, final full) | throw (IO.userError "no final state")
  require (k.cells.map (·.map (·.value)) == f.cells.map (·.map (·.value)))
    s!"the kept bindings change a value: {source}"

/-- An `await` statement writes its target in the captured scope, so a closure must keep a target it never reads. -/
private def awaitTarget : IO Unit := do
  let program ← IO.ofExcept (parse ("let seen = 0; function outer() { let r = 0; const set = async (x) => { r = await x; }; " ++
    "const show = async (x) => { await x; seen = r; }; set(1); show(2); } outer();"))
  let start := initialState W program.regions
  let .ok linked@([(_, env)]) s := link program (start default) | throw (IO.userError "expected one module")
  let .ok () done := (Machine.runUnits 400 (unitsOf linked) *> Machine.drainJobs 400 400) s
    | throw (IO.userError "the program must run")
  let .ok (.num value) _ := readVar env "seen" done | throw (IO.userError "expected a number")
  require (value == 1) s!"the target of the await kept its old value: {value}"

/-- The row of the last statement when `names` are bound to distinct cells, with `moved` bound to another one. -/
private def rows (stmt : Stmt) (names : List Name) (moved : Option Name) : List LinkedUnit :=
  let vars := names.zipIdx.map fun (x, k) => (x, (⟨0, if moved == some x then 100 + k else k⟩ : Addr))
  unitsOf [(⟨"main", [], [(0, stmt)], []⟩, ⟨vars, .undef, none⟩)]

private def bindings : IO Unit := do
  let names := ["a", "b", "c", "d", "unused", "shadowed"]
  let body := [Stmt.decl .let_ "shadowed" (.var "c"), .expr (.assign (.var "shadowed") (.var "d"))]
  let stmt := Stmt.decl .const "a" (.func (.mk (.fixed "") .normal false ["p"]
    [.expr (.var "b"), .block body, .ret (.var "p")]))
  let row := rows stmt names none
  for x in ["a", "b", "c", "d"] do
    require (sameUnits? row (rows stmt names (some x))).isNone s!"redirecting {x} went unnoticed"
  for x in ["unused", "shadowed"] do
    require (sameUnits? row (rows stmt names (some x))).isSome s!"{x} is not a name of the statement"
  -- The order of a module's bindings is not part of a statement's scope.
  let vars := names.zipIdx.map fun (x, k) => (x, (⟨0, k⟩ : Addr))
  require (sameUnits? row (unitsOf [(⟨"other", [], [(0, stmt)], []⟩, ⟨vars.reverse, .undef, none⟩)])).isSome
    "the order of the bindings changed the row"
  require (sameUnits? row (row ++ row)).isNone "a longer schedule matched"

def main : IO Unit := do
  bindings
  awaitTarget
  let sources := [
    "var a = 1; let b = a + 2; const c = [a, ...[b]]; const seen = '' + a + ',' + b + ',' + c.length + ',' + (typeof a);",
    "var a = 1; { let a = 2; var hoisted = a; } if (a) { hoisted += a; } else { a = 0; } const seen = '' + hoisted;",
    "const k = 'x', o = { [k]: 1, y: 2 }; const { [k]: p, y: q = k, z = p } = o; const seen = '' + p + ',' + q + ',' + z;",
    "const d = 3; const [e, , f = d, ...g] = [1, 2, undefined, 4]; const seen = '' + e + ',' + f + ',' + g.length;",
    "let n = 2, t = 0; for (let i = 0; i < n; i += 1) { t += i + n; } const seen = '' + t + ',' + n;",
    "let n = 2; for (var i = 0; i < n; i++) {} const seen = '' + i; while (n > 0) { n -= 1; }",
    "const xs = [1, 2]; let t = 0; for (const x of xs) { t += x; } let y; for (y of xs) { t += y; } const seen = '' + t;",
    "const m = 4; let s = ''; outer: for (const x of [1, 2]) { if (x == 2) { break outer; } s += m; } const seen = '' + s;",
    "const w = 5; let r; try { throw w; } catch (error) { r = error + w; } finally { r += w; } const seen = '' + r;",
    "const w = 5; let r = 0; switch (w) { case 5: r = w; break; default: r = 1; } const seen = '' + r;",
    "function f(a, b = g) { return a + b(h); } function g(x) { return x; } const h = 6; const seen = '' + f(h);",
    "const g = 1; const f = function self(k, ...rest) { return k ? self(0, g) : rest[0]; }; const seen = '' + f(1);",
    "const base = 2; const f = (x) => { var v = x + base; return () => v + base; }; const seen = '' + f(1)();",
    "const key = 'm', v = 3; const o = { [key]() { return v; }, get p() { return v + 1; } }; const seen = '' + o.m() + ',' + o.p;",
    "const v = 3, k = 'm'; class A { f = v; [k]() { return v; } static s = v + 1; static { A.t = v; } }\n" ++
      "const a = new A(); const seen = '' + a.f + ',' + a.m() + ',' + A.s + ',' + A.t;",
    "const v = 3; class A { constructor(x) { this.x = x; } } class B extends A { constructor() { super(v); this.y = v; } }\n" ++
      "const b = new B(); const seen = '' + b.x + ',' + b.y;",
    "let a = null; const o = { p: 1 }, k = 'p'; a ??= k; a &&= o[a]; a += o?.[k]; delete o[k]; a++; const seen = '' + a + ',' + (k in o);",
    "const p = 1; let r = 0; const f = async (x) => { const y = await x; r = y + p; }; f(p);",
    "const p = 'a'; const t = `${p}b`; let q = (p, t); q = p == t ? p : t; const seen = '' + q;",
    "const x = 7; const fail = () => { throw x; }; fail(); const seen = '' + x;"]
  for source in sources do
    sameWithWholeScope source (← IO.ofExcept (parse source))
