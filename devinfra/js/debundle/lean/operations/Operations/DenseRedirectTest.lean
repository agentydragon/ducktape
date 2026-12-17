module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Swap a marker and a copy. Only the import that supplies "input" changes. -/
private def program (xs ys : List Expr) (early reuse : Bool) : Program :=
  let tables : CoreJS.Module := ⟨"tables", [],
    [(0, .decl .const "x" (.arr xs)), (1, .decl .const "y" (.arr ys))],
    [("x", "x"), ("y", "y")]⟩
  let marker := (2, Stmt.decl .const "marker" (.num 7))
  let copy := (3, Stmt.decl .const "copy" (.arr [.spreadArg (.var "input")]))
  let name := if early then "y" else "x"
  let body := if early then [copy, marker] else [marker, copy]
  let again := (4, Stmt.decl .const "again" (.arr [.spreadArg (.var "copy")]))
  let body := if reuse then body ++ [again] else body
  ⟨"main", [tables, ⟨"main", [⟨"tables", [(name, "input")]⟩], body, [("copy", "copy")]⟩]⟩

private def check (a b : Program) (allowed : Bool) : IO Unit := do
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
    let published := checkLinkedMove ps pair true
    let proved := published.toOption.any fun r => r.proof.strength == .allOutcomes
    let expected := allowed && native
    unless proved == expected && old.isSome == expected && placed.isSome == expected && shared.isSome == expected do
      throw (IO.userError (s!"expected={expected}, legacy={old.isSome}, placed={placed.isSome}, " ++
        s!"shared={shared.isSome}, published={proved}"))
    if (DenseDecision.joint? ps work (some [1]) ⟨exported, empty⟩).isSome then
      throw (IO.userError "redirect accepted an unrelated swap")

public def main : IO Unit := do
  let a := [Expr.str "a"]
  for (xs, ys, allowed) in [(a, a, true), (a, [.str "b"], false), ([], [], true)] do
    for reuse in [false, true] do
      let early := program xs ys true reuse
      let late := program xs ys false reuse
      -- An empty result can be exported, but cannot supply the next
      -- spread at the original projection depth.
      let expected := allowed && !(xs.isEmpty && reuse)
      check late early expected
      check early late expected
