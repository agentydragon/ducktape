module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Swap a marker and a copy. Only the import that supplies "input" changes. -/
private def program (second : JSString) (early : Bool) : Program :=
  let tables : CoreJS.Module := ⟨"tables", [],
    [(0, .decl .const "x" (.arr [.str "a"])), (1, .decl .const "y" (.arr [.str second]))],
    [("x", "x"), ("y", "y")]⟩
  let marker := (2, Stmt.decl .const "marker" (.num 7))
  let copy := (3, Stmt.decl .const "copy" (.arr [.spreadArg (.var "input")]))
  let name := if early then "y" else "x"
  let body := if early then [copy, marker] else [marker, copy]
  ⟨"main", [tables, ⟨"main", [⟨"tables", [(name, "input")]⟩], body, [("copy", "copy")]⟩]⟩

private def check (a b : Program) (equal : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair a b)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let plan := ExactProjectedSwap.scriptFor rows.before.units rows.after.units
  unless plan == some [2] do throw (IO.userError "wrong exchange")
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary pair rows).mapError (·.reason))
  let some ⟨ready⟩ := work.initial | throw (IO.userError "different initial stores")
  for (ps, native) in [([HostPromise.nativeArrayIteration], true), ([], false)] do
    let old := checkDenseExchange? ps pair.before pair.after ready plan
    let placed := checkDensePlacement? ps pair rows work.initial (Thunk.mk fun _ => plan)
    let shared := DenseDecision.joint? ps work plan ⟨exported, empty⟩
    let expected := equal && native
    unless old.isSome == expected && placed.isSome == expected && shared.isSome == expected do
      throw (IO.userError s!"redirect: equal={equal}, native={native}, shared={shared.isSome}")
    if (DenseDecision.joint? ps work (some [1]) ⟨exported, empty⟩).isSome then
      throw (IO.userError "redirect accepted an unrelated swap")

public def main : IO Unit := do
  for (second, equal) in [(("a" : JSString), true), ("b", false)] do
    let early := program second true
    let late := program second false
    check late early equal
    check early late equal
