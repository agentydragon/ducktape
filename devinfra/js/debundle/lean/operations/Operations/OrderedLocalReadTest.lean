module

import Operations.OrderedMachine
import EsmSplit.CoreJS.LinkedPivotCheck
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def add (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

private inductive ReadCase where
  | literal
  | membership
  | instanceCheck
  | computed
  | record
  | array
  | method
  | branch

private def exercise (kind : DeclKind) (test : ReadCase) : IO Unit := do
  let keyword := if kind == .var then "var" else "const"
  let provider := "export const table = {value: 7}; export const key = 'value'; export const offset = 5;"
  let (imports, initializer, provider, expected) := match test with
    | .literal => ("alias", "alias['value']", "export const alias = {value: 7};", (7 : Float))
    | .membership => ("key, alias", "key in alias ? 7 : 0",
        "const proto = {get value() {throw 3;}}; export const alias = {__proto__: proto}, key = 'value';", 7)
    | .instanceCheck => ("item, Ctor", "item instanceof Ctor ? 7 : 0",
        "export function Ctor() {} export const item = new Ctor();", 7)
    | .computed => ("table, key, offset", "table[key] + offset", provider, 12)
    | .branch => ("table, key, offset", "!offset && table.missing() ? 0 : table[key] + offset", provider, 12)
    | .method => ("table, key, offset", "table[key](offset)",
        "export const table = {value: 7, read(x) {return this.value + x;}}; " ++
        "export const key = 'read'; export const offset = 5;", 12)
    | .array => ("table, key, offset", "[offset, table[key] + offset][1]", provider, 12)
    | .record => ("table, key, offset", "({value: 0, [key]: table[key] + offset}).value", provider, 12)
  let entry := "import {" ++ imports ++ "} from './provider.mjs'; " ++ keyword ++
    " cached = " ++ initializer ++ "; export const marker = 1; export {cached};"
  let input ← IO.ofExcept (add {} "entry.mjs" entry)
  let input ← IO.ofExcept (add input "provider.mjs" provider)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let op := Operation.move ⟨"entry.mjs", "cache.mjs", [1], .exact ["provider.mjs"]⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let .isTrue inOrder := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
    | throw (IO.userError "missing ordered links")
  let left ← IO.ofExcept (checkLink next.installed)
  let right ← IO.ofExcept (checkLink next.layout.installed)
  let us := OrderedMachine.active left
  let vs := OrderedMachine.active right
  let cached := fun (u : LinkedUnit) => u.stmt matches .decl _ "cached" _
  let [u] := us.filter cached | throw (IO.userError "missing original read")
  let [v] := vs.filter cached | throw (IO.userError "missing moved read")
  let .decl k x rhs := v.stmt | throw (IO.userError "wrong declaration")
  unless k == kind && u.env != v.env do throw (IO.userError "expected a changed scope")
  let inputs ← match test, rhs with
    | .literal, .get (.var receiver) (.str (.text "value")) => pure [receiver]
    | .membership, .cond (.hasProp (.var key) (.var base)) _ _ => pure [key, base]
    | .instanceCheck, .cond (.prim .instanceOf [.var item, .var ctor]) _ _ => pure [item, ctor]
    | .computed, .binary .add (.get (.var table) (.var key)) (.var offset) => pure [table, key, offset]
    | .branch, .cond (.logical _ (.unary _ (.var offset)) _) _ (.binary .add (.get (.var table) (.var key)) _) =>
      pure [table, key, offset]
    | .method, .callMethod (.var table) (.var key) [.var offset] => pure [table, key, offset]
    | .array, .get (.arr [.var offset, .binary .add (.get (.var table) (.var key)) _]) _ =>
      pure [table, key, offset]
    | .record, .get (.obj [_, .init (.var key) (.binary .add (.get (.var table) _) (.var offset))]) _ =>
      pure [table, key, offset]
    | _, _ => throw (IO.userError "unexpected initializer")
  let .isTrue ok := (inferInstance : Decidable (OrderedMachine.compatible us vs = true))
    | throw (IO.userError "unsupported linked declaration")
  have _transfer := OrderedMachine.ordered (next.orderedLinks inOrder) left right ok 56
  let some dest := v.env.vars.lookup x | throw (IO.userError "missing destination")
  unless (sameUnits? [u] [v]).isSome do throw (IO.userError "scope mismatch")
  -- Redirect each free input in turn, then the destination itself.
  for name in x :: inputs do
    let some wrong := v.env.vars.lookup (if name == x then inputs.head! else x)
      | throw (IO.userError "missing binding")
    let env := { v.env with vars := (name, wrong) :: v.env.vars.filter (·.1 != name) }
    if (sameUnits? [u] [(v.id, v.stmt, env)]).isSome then
      throw (IO.userError s!"accepted a different cell for {name}")
  -- An await under an otherwise supported operator can save its declaration frame.
  let paused : Stmt := .decl kind x (.binary .add (.prim .awaitValue [.var inputs.head!]) (.num 1))
  let before := [(u.id, paused, u.env)]
  let after := [(v.id, paused, v.env)]
  unless (sameUnits? before after).isSome && !OrderedMachine.compatible before after do
    throw (IO.userError "expected refusal of a pausing initializer with matching bindings")
  let .ok () s := Machine.runProgram true World.probe [] 64 next.layout.installed |
    throw (IO.userError "machine stopped")
  let .ok (.num result) _ := readCell dest s | throw (IO.userError "missing cached value")
  unless result == expected do throw (IO.userError "wrong cached value")
  let compatible (operand : Expr) :=
    let proto : Stmt := .decl kind x (.obj [.proto operand])
    OrderedMachine.compatible [(u.id, proto, u.env)] [(v.id, proto, v.env)]
  unless compatible .null do throw (IO.userError "rejected a constant prototype setter")
  if compatible (.prim .awaitValue [.var inputs.head!]) then
    throw (IO.userError "accepted a pausing prototype setter")

private def effects : IO Unit := do
  let provider := "export const table = {}; export const key = 'value'; " ++
    "export function add(x, y) { return x + y; }"
  let entry := "import {table, key, add} from './provider.mjs'; " ++
    "table[key] = add(7, 5); export const cached = table.value;"
  let input ← IO.ofExcept (add {} "entry.mjs" entry)
  let input ← IO.ofExcept (add input "provider.mjs" provider)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let op := Operation.move ⟨"entry.mjs", "write.mjs", [1], .exact ["provider.mjs"]⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
    | throw (IO.userError "expected an ordered move")
  let left ← IO.ofExcept (checkLink next.installed)
  let right ← IO.ofExcept (checkLink next.layout.installed)
  let some ⟨evidence⟩ := OrderedMachine.certify (next.orderedLinks ordered) left right
    | throw (IO.userError "no direct transfer for assignment of a call")
  have _runs := evidence.run left right 120
  let effect := fun (u : LinkedUnit) => u.stmt matches .expr (.assign (.member ..) (.call ..))
  let [u] := (OrderedMachine.active left).filter effect | throw (IO.userError "missing write")
  let [v] := (OrderedMachine.active right).filter effect | throw (IO.userError "missing moved write")
  unless u.env != v.env && (sameUnits? [u] [v]).isSome do
    throw (IO.userError "expected matching captures across changed environments")
  let .expr (.assign (.member (.var table) (.var key)) (.call (.var f) _)) := u.stmt
    | throw (IO.userError "unexpected assignment shape")
  for (name, other) in [(table, key), (key, table), (f, key)] do
    let some addr := v.env.vars.lookup other | throw (IO.userError "missing input")
    let env := { v.env with vars := (name, addr) :: v.env.vars }
    if (sameUnits? [u] [(v.id, v.stmt, env)]).isSome then
      throw (IO.userError s!"accepted a shadowed {name}")
  let compatible (arg : Expr) :=
    let stmt := Stmt.expr (.assign (.member (.var table) (.var key)) (.call (.var f) [arg]))
    OrderedMachine.compatible [(u.id, stmt, u.env)] [(v.id, stmt, v.env)]
  unless compatible (.spreadArg (.var table)) do
    throw (IO.userError "rejected a spread operand with matching bindings")
  let pause := Expr.prim .awaitValue [.var key]
  for arg in [pause, .spreadArg pause] do
    if compatible arg then throw (IO.userError "accepted a pausing operand under a call")
  let cells ← IO.ofExcept (EntryExports.resolve next.layout.installed.entry right.linked)
  let some addr := cells.lookup "cached" | throw (IO.userError "missing cached export")
  let .ok () s := Machine.runProgram true World.probe [] 128 next.layout.installed
    | throw (IO.userError "moved write stopped")
  let .ok (.num 12) _ := readCell addr s | throw (IO.userError "lost the moved write")

private def abruptOperands : IO Unit := do
  let first := Expr.call (.func (.mk (.fixed "") .normal false []
    [.expr (.prim .log [.str "first"]), .throw (.num 19)])) []
  let later := Expr.prim .log [.str "later"]
  for expr in [Expr.get first later, .hasProp first later, .prim .instanceOf [first, later]] do
    unless (MachineScope.check expr).isSome do throw (IO.userError "refused a throwing operand")
    let .throw (.num 19) s := Machine.runProgram true World.probe [] 128 (.single [.expr expr])
      | throw (IO.userError "lost operand throw")
    unless s.out == #["first"] do throw (IO.userError "wrong operand order or state after throw")
  let pause := Expr.prim .awaitValue [.var "pending"]
  for expr in [Expr.get (.var "item") pause, .hasProp (.str "key") pause, .prim .instanceOf [pause, .var "Ctor"]] do
    if (MachineScope.check expr).isSome then throw (IO.userError "accepted a pausing operand")

public def main : IO Unit := do
  effects
  abruptOperands
  exercise .const .membership
  exercise .const .instanceCheck
  exercise .var .literal
  exercise .const .literal
  exercise .const .computed
  exercise .const .record
  exercise .const .array
  exercise .const .method
  exercise .const .branch
