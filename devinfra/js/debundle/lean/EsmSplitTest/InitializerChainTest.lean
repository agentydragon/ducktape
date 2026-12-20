module

import EsmSplit.CoreJS.Transformation.Initializer.InitializerChain
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.InitializerCallBody CoreJS.LinkedBehavior

private def effect (message : JSString) (value : Float) : Expr :=
  .seq (.prim .log [.str message]) (.num value)

private def provider (id : Nat) (name helper : String) (body : Expr) : Module :=
  ⟨name, [], [(id, .decl .const helper (.func (.mk (.fixed helper) .arrow false [] [.ret body])))],
    [(helper, helper)]⟩

private def entry (first second : Expr) (imports : List Import) : Module :=
  ⟨"entry.mjs", imports,
    [(1, .decl .const "first" first), (5, .decl .const "second" second),
      (9, .expr (.prim .log [.str "after"]))],
    [("first", "first"), ("second", "second")]⟩

public def main : IO Unit := do
  let first := effect "first" 1
  let second := effect "second" 2
  let firstModule := provider 3 "first.mjs" "initFirst" first
  let secondModule := provider 4 "second.mjs" "initSecond" second
  let firstImport : Import := ⟨firstModule.name, [("initFirst", "initFirst")]⟩
  let secondImport : Import := ⟨secondModule.name, [("initSecond", "initSecond")]⟩
  let runFirst := Expr.call (.var "initFirst") []
  let runSecond := Expr.call (.var "initSecond") []
  let original : Program := ⟨"entry.mjs", [entry first second []]⟩
  let middle : Program := ⟨"entry.mjs", [entry runFirst second [firstImport], firstModule]⟩
  let final : Program :=
    ⟨"entry.mjs", [entry runFirst runSecond [firstImport, secondImport], firstModule, secondModule]⟩
  let firstPair ← IO.ofExcept (checkProbePair original middle)
  let secondPair ← IO.ofExcept (checkProbePair middle final)
  if (checkLinkedInitializer? firstPair ["entry.mjs"] 3 1 0).isSome then
    throw (IO.userError "two exhausted executions cannot certify the helper")
  let some ⟨firstChecked⟩ := checkLinkedInitializer? firstPair ["entry.mjs"] 3 1 |
    throw (IO.userError "could not check the first extraction")
  let some ⟨secondChecked⟩ := checkLinkedInitializer? secondPair ["entry.mjs"] 4 5 |
    throw (IO.userError "could not check the second extraction against the first")
  have _chain := firstChecked.add secondChecked
  let _exports : PreservesOriginalExports original final ["entry.mjs"] :=
    PreservesOriginalExports.trans firstChecked.originalExports secondChecked.originalExports firstPair.after
  let .ok () s := Machine.runProgram World.probe [] 64 original | throw (IO.userError "source did not complete")
  let .ok () t := (Machine.runProgram World.probe [] 64 final).eraseRows [5, 4] |
    throw (IO.userError "candidate did not complete")
  unless t.out == #["first", "second", "after"] && (StateMatch.probe s t).isSome do
    throw (IO.userError "clearing both helper rows failed to recover the complete source state")
