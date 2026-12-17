module

import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Swap a marker and a copy, redirecting the import that supplies "input". -/
private def program (xs ys : List Expr) (early reuse : Bool)
    (sources : List Name := ["input"]) (other : Name := "x") : Program :=
  let tables : CoreJS.Module := ⟨"tables", [],
    [(0, .decl .const "x" (.arr xs)), (1, .decl .const "y" (.arr ys))],
    [("x", "x"), ("y", "y")]⟩
  let marker := (2, Stmt.decl .const "marker" (.num 7))
  let args := sources.map fun src => Expr.spreadArg (.var src)
  let copy := (3, Stmt.decl .const "copy" (.arr args))
  let name := if early then "y" else "x"
  let body := if early then [copy, marker] else [marker, copy]
  let again := (4, Stmt.decl .const "again" (.arr [.spreadArg (.var "copy")]))
  let body := if reuse then body ++ [again] else body
  ⟨"main", [tables, ⟨"main", [⟨"tables", [(name, "input"), (other, "other")]⟩], body, [("copy", "copy")]⟩]⟩

private def check (a b : Program) (allowed : Bool) (joint := true) : IO Unit := do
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
    unless proved == expected && old.isSome == expected && placed.isSome == expected &&
        shared.isSome == (expected && joint) do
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
  for sources in [["input", "other"], ["other", "input"]] do
    for (ys, allowed) in [(a, true), ([.str "b"], false)] do
      let early := program a ys true true sources
      let late := program a ys false true sources
      check late early allowed
      check early late allowed
  -- Two equal redirects still exceed the one-binding exception.
  let both := ["input", "other"]
  check (program a a false false both) (program a a true false both "y") true false
  -- A single changed operand still needs the fallback: [...other] reads
  -- x and [...input] reads y. The two arrays contain the same string.
  -- A separate rule could compare the two reached snapshots before
  -- accepting the rename, keeping the original traces and destinations.
  let late := program a a false false ["other"]
  let early := program a a true false ["input"]
  check late early true false
  check early late true false
