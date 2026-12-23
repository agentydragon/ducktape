module

import Checker.Exchange.Transfer
import Checker.Machine.Compose
import Checker.PivotObservation
import Checker.Schedule

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"entry", [⟨"entry", [], rows, [("Box","Box")]⟩]⟩

private def checkHeritage : IO Unit := do
  let base := (0, Stmt.decl .let_ "Base" (.cls (.fixed "Base") true
    (.mk (.fixed "Base") .classCtor false [] []) []))
  let peer := (1, Stmt.decl .const "flag" (.bool true))
  let box := (2, Stmt.decl .let_ "Box" (.derived (.fixed "Box") true (.var "Base") [] none))
  let source := program [base, peer, box]
  let machine ← IO.ofExcept (MachineFamily.check source (program [base, box, peer]))
  checkPivotExport machine "Box" 8
  let unsafeOrder ← IO.ofExcept (checkProbePair source (program [peer, box, base]))
  if (checkLinkedMove [] unsafeOrder true).isOk then
    throw (IO.userError "moved Box before its parent was initialized")

/-- The provider initializes a live binding through a long sequence of copies.
A class can read the import on either side of a local declaration, but it
cannot read that declaration until the declaration has run. -/
private def importedPrefix : IO Unit := do
  let copies := (List.range 512).map fun i =>
    (i+1, Stmt.decl .const s!"value{i+1}" (.var s!"value{i}"))
  let provider : Module := ⟨"provider", [], (0,.decl .const "value0" (.num 7)) :: copies, [("value","value512")]⟩
  let localCopy := (513, Stmt.decl .const "copy" (.var "input"))
  let name := DisplayName.fixed "Box"
  let ctor := Func.mk name .classCtor false [] []
  let entry := fun body => Program.mk "entry" [provider,
    ⟨"entry", [⟨"provider",[("value","input")]⟩], body, [("Box","Box")]⟩]
  for key in ["input","copy"] do
    let cls := (514, Stmt.decl .let_ "Box" (.cls name false ctor [.field true (.str "tag") (.var key)]))
    let pair ← IO.ofExcept (checkProbePair (entry [localCopy,cls]) (entry [cls,localCopy]))
    let result := checkLinkedMove [] pair true
    if key == "input" then
      let .ok (.exchanged _ none (.machine machine)) := result
        | throw (IO.userError "lost the provider's initialized binding")
      checkPivotExport machine "Box" 32
    else if result.isOk then
      throw (IO.userError "class read an uninitialized local copy")

public def main : IO Unit := do
  checkHeritage
  importedPrefix
  let seed := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let name := DisplayName.fixed "Box"
  let ctor := Func.mk name .classCtor false [] []
  let cls := (2, Stmt.decl .let_ "Box" (.cls name false ctor [.field true (.str "tag") (.num 1)]))
  let pair ← IO.ofExcept (checkProbePair (program [seed,read,cls]) (program [seed,cls,read]))
  let .exchanged _ none plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an actual class exchange")
  let .machine machine := plan | throw (IO.userError "missing all-budget pivot proof")
  checkPivotExport machine "Box" 10
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let steps := ExchangeScript.scriptFor work.rows.before.units work.rows.after.units
  let early := (1,Stmt.expr (.var "Box"))
  let changed ← IO.ofExcept (checkProbePair (program [seed,early,cls]) (program [seed,cls,early]))
  if (checkLinkedMove [] changed true).isOk then throw (IO.userError "accepted a read of the uninitialized class")
  -- The composition has no restriction on the number of fields.
  let longer := (2,Stmt.decl .let_ "Box" (.cls name false ctor
    [.field true (.str "tag") (.num 1), .field true (.str "extra") (.num 2)]))
  let outside ← IO.ofExcept (checkProbePair (program [seed,read,longer]) (program [seed,longer,read]))
  let .exchanged _ none (.machine _) ← IO.ofExcept (checkLinkedMove [] outside true)
    | throw (IO.userError "missing two-field class proof")
  unless (MachineRoute.before? [] pair.before pair.after 0 none).isSome do
    throw (IO.userError "bare class pair lost its proof")
  for route in [some (.script work (.supplied none)), some (.script work (some [0]))] do
    if (MachineRoute.before? [] pair.before pair.after 0 route).isSome then
      throw (IO.userError "accepted a missing or stale class script")
  unless plan.strength == .allOutcomes && steps == some [1] && plan.checkedFor?.isSome do
    throw (IO.userError "unexpected class script or guarantee")
  for n in [0,2] do
    unless (MachineRoute.before? [] pair.before pair.after n (some (.script work steps))).isSome do
      throw (IO.userError "missing bounded class transfer")
  let [first, peer, (id, .decl .let_ x _, env)] := work.left | throw (IO.userError "missing class pivot")
  let effect : LinkedUnit := (id, .decl .let_ x (.cls name false ctor [.field true (.str "tag") (.var x)]), env)
  if (Compose.compareScript? pair.before.ready [first,peer,effect] [first,effect,peer] steps).isSome then
    throw (IO.userError "certified a static initializer reading its own TDZ")
  for n in [8,9,10] do
    for (rows,s) in [(work.left,pair.before.ready), (work.right,pair.after.ready)] do
      match Machine.runUnits n rows s with
      | .fuel => unless n < 10 do throw (IO.userError "class did not complete at ten")
      | .ok () _ => unless n == 10 do throw (IO.userError "class completed early")
      | _ => throw (IO.userError "unexpected class outcome")
  let key := (0, Stmt.decl .const "key" (.str "tag"))
  let independent := (1, Stmt.decl .const "independent" (.bool true))
  let base := (2, Stmt.decl .let_ "Base" (.cls (.fixed "Base") true
    (.mk (.fixed "Base") .classCtor false [] []) []))
  let keyed := (3, Stmt.decl .let_ "Box" (.derived name true (.var "Base")
    [.field true (.var "key") (.num 1)] none))
  let source := program [base, key, independent, keyed]
  let family ← IO.ofExcept (MachineFamily.check source (program [base, key, keyed, independent]))
  checkPivotExport family "Box" 12
  let beforeKey ← IO.ofExcept (checkProbePair source (program [base, keyed, key, independent]))
  if (checkLinkedMove [] beforeKey true).isOk then
    throw (IO.userError "moved the class before the computed key was initialized")
