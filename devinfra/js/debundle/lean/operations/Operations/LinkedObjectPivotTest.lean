module

import NativeJs.Input
import Operations.Graph
import Operations.DeploymentStartup
import Operations.ExchangeTransfer
import Operations.LinkedPivotPlacement
import Operations.Schedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (body : List (Nat × Stmt)) :=
  Program.mk "entry" [⟨"entry", [], body, [("box", "box")]⟩]

private def checkBox (p : Program) (world : World) (display : Display) : IO Unit := do
  let some names := exports world p | throw (IO.userError "missing exports")
  let some c := names.lookup "box" | throw (IO.userError "missing box export")
  let .fuel := Machine.runProgram world display 8 p | throw (IO.userError "box completed at eight ticks")
  let .ok () t := Machine.runProgram world display 12 p | throw (IO.userError "box failed at twelve ticks")
  let .ok (.obj a) _ := readCell c t | throw (IO.userError "box export was not initialized")
  let some o := t.objAt a | throw (IO.userError "exported box is absent from the heap")
  unless o.props.lookup (.str "tag") == some (.data (.num 1) true true true) do
    throw (IO.userError "exported box lost its tag")

private def deployment : IO Unit := do
  let text := "const seed = 7; seed; seed; export const box = {tag: 1};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let request := Operation.move ⟨entry, "early.mjs", [0,3], .exact []⟩
  let moved ← IO.ofExcept ((graph.apply request []).mapError (·.reason))
  let .behavioral .upToStop _ (.script _ (some [2,1])) := moved.layout.proof
    | throw (IO.userError "expected the two-read deployment script")
  let d : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  let startup ← IO.ofExcept (moved.checkDeploymentStartup d)
  let world := (HostPromise.premisesFor moved.promises).startupWorld d.world
  checkBox moved.installed world moved.startupDisplay
  checkBox startup.candidate world moved.startupDisplay

/-- Two reads have distinct unit identities but resolve to one protected
cell. Record the actual saved script before extending the single-swap rule. -/
private def sequence : IO Unit := do
  let init := (0, Stmt.decl .const "seed" (.num 7))
  let r := Stmt.expr (.var "seed")
  let obj := (3, Stmt.decl .const "box" (.obj [.init (.str "tag") (.num 1)]))
  let p := program [init, (1,r), (2,r), obj]
  let q := program [init, obj, (1,r), (2,r)]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict (some first) (.script work steps) ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected the two-read pivot to retain its script")
  let .seed _ := verdict | throw (IO.userError "two-read object fell back to the legacy checker")
  let .ok baseline := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "linked checker refused the object sequence")
  let .error raw := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "object sequence no longer needs weak placement")
  unless baseline.strength == verdict.strength && raw.reason == first.get.reason do
    throw (IO.userError "changed the object verdict or its first refusal")
  let other := (2,Stmt.expr (.var "box"))
  let bad ← IO.ofExcept (checkProbePair (program [init,(1,r),other,obj]) (program [init,obj,(1,r),other]))
  if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted a read of the uninitialized object")
  unless verdict.strength == .upToStop && steps == some [2,1] do
    throw (IO.userError "unexpected two-read script")
  for n in [0,4] do
    unless (MachineRoute.before? [] pair.before pair.after n (some (.script work steps))).isSome do
      throw (IO.userError "missing the bounded two-read object transfer")
  if (MachineRoute.before? [] pair.before pair.after 4 none).isSome ||
      (MachineRoute.before? [] pair.before pair.after 4 (some (.script work (some [2])))).isSome then
    throw (IO.userError "bounded route accepted a missing or stale script")
  let compare := LinkedPivotPlacement.compare? pair.before.ready work.left work.right
  if (compare (some [2])).isSome || (compare (some [1,2])).isSome || (compare (some [2,2])).isSome then
    throw (IO.userError "accepted a stale or malformed two-read insertion")
  let [seed, r1, (id, .expr (.var x), reader), pivot] := work.left
    | throw (IO.userError "missing interior read fixture")
  let some box := reader.vars.lookup "box" | throw (IO.userError "missing object cell")
  let interior : LinkedUnit := (id, .expr (.var x), {reader with vars := (x, box) :: reader.vars})
  let r3 : LinkedUnit := (4, r1.stmt, r1.env)
  let left := [seed, r1, interior, r3, pivot]
  let right := [seed, pivot, r1, interior, r3]
  if (LinkedPivotPlacement.compare? pair.before.ready left right (some [3,2,1])).isSome then
    throw (IO.userError "accepted an interior read captured by the moved declaration")
  let .throw (.error .reference _) _ := Machine.runUnits 12 left pair.before.ready
    | throw (IO.userError "expected the interior read to throw in the source")
  let .ok () _ := Machine.runUnits 12 right pair.before.ready
    | throw (IO.userError "expected the advanced object to initialize that cell")

public def main : IO Unit := do
  sequence
  deployment
  let init := (0, Stmt.decl .const "seed" (.num 7))
  let read := (1, Stmt.expr (.var "seed"))
  let obj := (2, Stmt.decl .const "box" (.obj [.init (.str "tag") (.num 1)]))
  let p := program [init, read, obj]
  let q := program [init, obj, read]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .exchanged _ verdict (some firstFailure) plan ← IO.ofExcept (checkLinkedMove [] pair true)
    | throw (IO.userError "expected an exchange")
  unless verdict.strength == .upToStop && (plan.checkedFor? pair).isNone do
    throw (IO.userError "changed the allocation placement guarantee")
  let .script work steps := plan | throw (IO.userError "object pivot already has a saved family")
  let .ordinary _ := verdict | throw (IO.userError "expected the original singleton record fallback")
  let .ok baseline := checkLinkedSchedules [] pair.before pair.after {}
    | throw (IO.userError "singleton record was refused by the linked checker")
  let .error exact := StableRead.check [] pair.before.ready work.rows.before.units work.rows.after.units steps
    | throw (IO.userError "singleton record no longer needs weak placement")
  unless exact.reason == firstFailure.get.reason && baseline.strength == verdict.strength do
    throw (IO.userError "changed the singleton record verdict or its first refusal")
  let stale := some [0]
  if (MachineRoute.before? [] pair.before pair.after 0 (some (.script work stale))).isSome ||
      (MachineRoute.before? [] pair.before pair.after 0 none).isSome then
    throw (IO.userError "accepted an absent or stale singleton record script")
  let early := (1,Stmt.expr (.var "box"))
  let bad ← IO.ofExcept (checkProbePair (program [init,early,obj]) (program [init,obj,early]))
  if (checkLinkedMove [] bad true).isOk then throw (IO.userError "accepted a read of the uninitialized box")
  -- Two literal fields are outside this checked family even though both are numeric.
  let longer := (2,Stmt.decl .const "box" (.obj [.init (.str "tag") (.num 1), .init (.str "extra") (.num 2)]))
  let other ← IO.ofExcept (checkProbePair (program [init,read,longer]) (program [init,longer,read]))
  let w := MachineFamily.prepare other (OrderedMachine.scheduleRows other)
  if (SeedReadPivot.check? w steps (Thunk.mk fun _ => IncomingRegions.prepare? other.before.ready)).isSome then
    throw (IO.userError "saved singleton evidence accepted an unrelated record shape")
  checkBox p World.probe []
  checkBox q World.probe []
  let atBound (k : Nat) := MachineRoute.before? [] pair.before pair.after k (some (.script work steps))
  unless (atBound 0).isSome && (atBound 4).isSome do
    throw (IO.userError "missing bounded object transfer")
  unless steps == some [1] do throw (IO.userError "expected the swap after the seed")
  let [first, peer, (id, .decl .const name _, env)] := work.left
    | throw (IO.userError "unexpected linked object fixture")
  let cyclic : LinkedUnit := (id, .decl .const name (.obj [.init (.str "tag") (.var name)]), env)
  if (LinkedPivotPlacement.compare? pair.before.ready [first, peer, cyclic]
        [first, cyclic, peer] steps).isSome then
    throw (IO.userError "certified an object initializer that reads its own TDZ cell")
  for fuel in [0,3,4,8,11,12] do
    for (rows,ready) in [(unitsOf pair.before.linked, pair.before.ready),
        (unitsOf pair.after.linked, pair.after.ready)] do
      match Machine.runUnits fuel rows ready with
      | .fuel => unless fuel < 12 do throw (IO.userError "object did not finish at twelve ticks")
      | .ok () _ => unless fuel == 12 do throw (IO.userError "unbudgeted object allocation")
      | _ => throw (IO.userError "unexpected object completion")
