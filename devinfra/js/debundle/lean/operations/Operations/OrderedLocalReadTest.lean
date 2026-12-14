module

import Operations.OrderedGlobalRead
import EsmSplit.CoreJS.LinkedPivotCheck
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def add (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

private def exercise (kind : DeclKind) : IO Unit := do
  let keyword := if kind == .var then "var" else "const"
  let entry := "import {alias} from './provider.mjs'; " ++ keyword ++
    " cached = alias['value']; export const marker = 1; export {cached};"
  let input ← IO.ofExcept (add {} "entry.mjs" entry)
  let input ← IO.ofExcept (add input "provider.mjs" "export const alias = {value: 7};")
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let op := Operation.move ⟨"entry.mjs", "cache.mjs", [1], .exact ["provider.mjs"]⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let .isTrue inOrder := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
    | throw (IO.userError "missing ordered links")
  let left ← IO.ofExcept (checkLink next.installed)
  let right ← IO.ofExcept (checkLink next.layout.installed)
  let us := OrderedMachine.active left
  let vs := OrderedMachine.active right
  let [u] := us.filter (fun u => OrderedGlobalRead.live u.stmt) | throw (IO.userError "missing original read")
  let [v] := vs.filter (fun u => OrderedGlobalRead.live u.stmt) | throw (IO.userError "missing moved read")
  let .decl k x (.get (.var receiver) (.str key)) := v.stmt | throw (IO.userError "wrong expression")
  unless k == kind && key == .text "value" && u.env != v.env do
    throw (IO.userError "expected a literal read with a changed scope")
  let .isTrue ok := (inferInstance : Decidable (OrderedGlobalRead.compatible us vs = true))
    | throw (IO.userError "unsupported linked declaration")
  have _transfer := OrderedGlobalRead.ordered (next.orderedLinks inOrder) left right ok 54
  let some dest := v.env.vars.lookup x | throw (IO.userError "missing destination")
  let some base := v.env.vars.lookup receiver | throw (IO.userError "missing receiver")
  unless (sameUnits? [u] [v]).isSome do throw (IO.userError "scope mismatch")
  for (name, wrong) in [(x, base), (receiver, dest)] do
    let env := { v.env with vars := (name, wrong) :: v.env.vars.filter (·.1 != name) }
    if (sameUnits? [u] [(v.id, v.stmt, env)]).isSome then
      throw (IO.userError s!"accepted a different cell for {name}")
  let .ok () s := Machine.runProgram true World.probe [] 64 next.layout.installed |
    throw (IO.userError "machine stopped")
  let .ok (.num 7) _ := readCell dest s | throw (IO.userError "missing cached value")

public def main : IO Unit := do
  exercise .var
  exercise .const
