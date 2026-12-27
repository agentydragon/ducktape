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

private def describe : Val → String
  | .num n => toString n
  | .str s => s!"'{s}'"
  | _ => "non-number/non-string"

private def wholeUnits (linked : List (Module × Env)) : List LinkedUnit :=
  linked.flatMap fun (m, env) => m.body.map fun (id, stmt) => (id, stmt, env)

/-- Start before hoisting. Using the result of `link` as both initial states
would give even the reference run functions created from trimmed rows. -/
private def wholeLink (p : Program) : M W (List (Module × Env)) := do
  checkIdentities p.tops
  let frames ← declareTops p.tops
  let linked ← CoreJS.lift (p.scopes frames p.loaded)
  initFunctions ((wholeUnits linked).mergeSort fun a b => decide (a.id ≤ b.id))
  pure linked

/-- Both executions still share lowering and `makeFunc`. Check the actual
completion and a hand-computed observation even when every cell agrees. -/
private def sameWithWholeScope (source : String) (program : Program) (expected : Val)
    (thrown : Option Val := none) : IO Unit := do
  let start := initialState W program.regions default
  let run := fun (label : String) (linker : Program → M W (List (Module × Env)))
      (units : List (Module × Env) → List LinkedUnit) => do
    let .ok linked ready := linker program start
      | throw (IO.userError s!"{label} does not link: {source}")
    let rows := units linked
    let result := (Machine.runUnits 400 rows *> Machine.drainJobs 400 400) ready
    let done ← match result, thrown with
      | .ok _ s, none => pure s
      | .throw value s, some wanted =>
        require (value == wanted) s!"{label} threw the wrong value: {how result}: {source}"
        pure s
      | _, _ => throw (IO.userError s!"unexpected {label} completion: {how result}: {source}")
    let some (_, env) := linked.find? (·.1.name == program.entry) | throw (IO.userError "missing entry")
    let .ok seen _ := readVar env "seen" done | throw (IO.userError s!"{label} missing observation: {source}")
    require (seen == expected) s!"{label} saw {describe seen}, expected {describe expected}: {source}"
    pure (done.cells.map (·.map (·.value)))
  let full ← run "whole" wholeLink wholeUnits
  let kept ← run "trimmed" link unitsOf
  require (kept == full) s!"the kept bindings change a value: {source}"

private def captures : IO Unit := do
  -- No read of the target in the writer, even in the innermost function.
  -- The hoisted factory is called before its definition.
  let cases : List (String × Val) := [
    ("let seen = 0; const put = make(3); put(4); function make(n) { return x => { seen = x + n; }; }", .num 7),
    ("let seen = 0; class Box { constructor(x) { seen = x; } } new Box(17);", .num 17),
    ("let seen = 0; const put = x => () => { [seen] = [x]; }; put(11)();", .num 11),
    ("let seen = 0; function outer() { let r = 0; const set = async (x) => { r = await x; }; " ++
      "const show = async (x) => { await x; seen = r; }; set(1); show(2); } outer();", .num 1),
    ("let seen = 1; function outer(seen) { return () => { seen += 3; return seen; }; } " ++
      "const next = outer(5); const first = next(); seen = seen * 100 + first * 10 + next();", .num 191),
    ("let seen = 0; let reason = 2; let saved; try { throw 5; } catch (reason) { " ++
      "saved = () => { seen = reason; }; } finally { reason = 9; } saved();", .num 5)]
  for (source, expected) in cases do
    sameWithWholeScope source (← IO.ofExcept (parse source)) expected
  let abrupt := "const x = 7; let seen = 0; const fail = () => { try { throw x; } " ++
    "finally { seen = 13; } }; fail(); seen = 99;"
  sameWithWholeScope abrupt (← IO.ofExcept (parse abrupt)) (.num 13) (some (.num 7))

/-- Both exported cells start equal. The entry observes a write through
a closure returned by an imported function, then reads the live aliases. -/
private def liveImports : IO Unit := do
  let entry := "import { left as a, right as b, make } from './provider.mjs'; " ++
    "const put = make(); put(8); export const seen = 10 * a + b;"
  let main ← IO.ofExcept (NativeJS.resolveSource entry)
  for (target, expected) in [("left", 80), ("right", 8)] do
    let provider := "export let left = 0; export let right = 0; " ++
      "export function make() { return value => { " ++ target ++ " = value; }; }"
    let dep ← IO.ofExcept (NativeJS.resolveSource provider)
    let p ← IO.ofExcept (LinkedInput.program main.program (({} : ESTree.Files).insert "provider.mjs" dep.program) {})
    sameWithWholeScope (provider ++ entry) p (.num (Float.ofNat expected))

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

/-- Redirect only the write destination. A closure that never runs cannot
expose this mistake through final cell values. Build the code here without
parsing it or asking the resolver which names should be captured. -/
private def latentWriter : IO Unit := do
  let names := ["factory", "target", "value"]
  let writer := Expr.func (.mk (.fixed "") .normal false ["value"]
    [.expr (.assign (.var "target") (.var "value"))])
  for shadow in [false, true] do
    let params := if shadow then ["target"] else []
    let stmt := Stmt.funDecl (.mk (.fixed "factory") .normal false params [.ret writer])
    let original := rows stmt names none
    require ((sameUnits? original (rows stmt names (some "target"))).isSome == shadow)
      s!"wrong scope for a nested write (shadowed: {shadow})"
    require (sameUnits? original (rows stmt names (some "value"))).isSome
      "the writer parameter captured a module binding"

def main : IO Unit := do
  bindings
  latentWriter
  captures
  liveImports
  let sources : List (String × String) := [
    ("var a = 1; let b = a + 2; const c = [a, ...[b]]; const seen = '' + a + ',' + b + ',' + c.length + ',' + (typeof a);", "1,3,2,number"),
    ("var a = 1; { let a = 2; var hoisted = a; } if (a) { hoisted += a; } else { a = 0; } const seen = '' + hoisted;", "3"),
    ("const k = 'x', o = { [k]: 1, y: 2 }; const { [k]: p, y: q = k, z = p } = o; const seen = '' + p + ',' + q + ',' + z;", "1,2,1"),
    ("const d = 3; const [e, , f = d, ...g] = [1, 2, undefined, 4]; const seen = '' + e + ',' + f + ',' + g.length;", "1,3,1"),
    ("let n = 2, t = 0; for (let i = 0; i < n; i += 1) { t += i + n; } const seen = '' + t + ',' + n;", "5,2"),
    ("let n = 2; for (var i = 0; i < n; i++) {} const seen = '' + i; while (n > 0) { n -= 1; }", "2"),
    ("const xs = [1, 2]; let t = 0; for (const x of xs) { t += x; } let y; for (y of xs) { t += y; } const seen = '' + t;", "6"),
    ("const m = 4; let s = ''; outer: for (const x of [1, 2]) { if (x == 2) { break outer; } s += m; } const seen = '' + s;", "4"),
    ("const w = 5; let r; try { throw w; } catch (error) { r = error + w; } finally { r += w; } const seen = '' + r;", "15"),
    ("const w = 5; let r = 0; switch (w) { case 5: r = w; break; default: r = 1; } const seen = '' + r;", "5"),
    ("function f(a, b = g) { return a + b(h); } function g(x) { return x; } const h = 6; const seen = '' + f(h);", "12"),
    ("const g = 1; const f = function self(k, ...rest) { return k ? self(0, g) : rest[0]; }; const seen = '' + f(1);", "1"),
    ("const base = 2; const f = (x) => { var v = x + base; return () => v + base; }; const seen = '' + f(1)();", "5"),
    ("const key = 'm', v = 3; const o = { [key]() { return v; }, get p() { return v + 1; } }; const seen = '' + o.m() + ',' + o.p;", "3,4"),
    ("const v = 3, k = 'm'; class A { f = v; [k]() { return v; } static s = v + 1; static { A.t = v; } }\n" ++
      "const a = new A(); const seen = '' + a.f + ',' + a.m() + ',' + A.s + ',' + A.t;", "3,3,4,3"),
    ("const v = 3; class A { constructor(x) { this.x = x; } } class B extends A { constructor() { super(v); this.y = v; } }\n" ++
      "const b = new B(); const seen = '' + b.x + ',' + b.y;", "3,3"),
    ("let a = null; const o = { p: 1 }, k = 'p'; a ??= k; a &&= o[a]; a += o?.[k]; delete o[k]; a++; const seen = '' + a + ',' + (k in o);", "3,false"),
    ("const p = 1; let seen = ''; const f = async (x) => { const y = await x; seen = '' + (y + p); }; f(p);", "2"),
    ("const p = 'a'; const t = `${p}b`; let q = (p, t); q = p == t ? p : t; const seen = '' + q;", "ab")]
  for (source, seen) in sources do
    sameWithWholeScope source (← IO.ofExcept (parse source)) (.str seen)
