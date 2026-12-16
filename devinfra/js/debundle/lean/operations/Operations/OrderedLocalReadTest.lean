module

import Operations.OrderedMachine
import EsmSplit.CoreJS.LinkedPivotCheck
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def add (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

private def exercise (kind : DeclKind) (computed := false) : IO Unit := do
  let keyword := if kind == .var then "var" else "const"
  let (imports, initializer, provider) := if computed then
      ("table, key, offset", "table[key] + offset",
       "export const table = {value: 7}; export const key = 'value'; export const offset = 5;")
    else
      ("alias", "alias['value']", "export const alias = {value: 7};")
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
  let inputs ← match computed, rhs with
    | false, .get (.var receiver) (.str (.text "value")) => pure [receiver]
    | true, .binary .add (.get (.var table) (.var key)) (.var offset) => pure [table, key, offset]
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
  unless result == (if computed then 12 else 7) do throw (IO.userError "wrong cached value")

public def main : IO Unit := do
  exercise .var
  exercise .const
  exercise .const true
