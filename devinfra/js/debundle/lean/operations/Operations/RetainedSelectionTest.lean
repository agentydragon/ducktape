module

import Operations.BatchSelection
import Operations.PairedComparison
import Operations.StartupTransfer
import Operations.MachineCheckpoint
import Operations.WeakMapMachine
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private abbrev admitted := HostPremises.ecmascript.specialize World.probe

private instance : DecidableEq admitted.σ := inferInstanceAs (DecidableEq Unit)

/-- The plain offer runs the key initializer before the unanswered WeakMap
lookup. Only the retained offer preserves the source checkpoint here. -/
private def probe (source plain retained : Program) : IO Unit := do
  let linked ← IO.ofExcept (checkLink source)
  let some row := (unitsOf linked.linked).find? (·.id == 1) | throw (IO.userError "missing key row")
  let some key := row.env.vars.lookup "key" | throw (IO.userError "missing key cell")
  for (program, moved) in [(source,false), (plain,true), (retained,false)] do
    let l ← IO.ofExcept (checkLink program)
    let rows := unitsOf l.linked
    let order := if moved then [1,0,2,3] else [0,1,2,3]
    unless rows.map (·.id) == order && (rows.find? (·.id == 1)).bind (·.env.vars.lookup "key") == some key do
      throw (IO.userError "unexpected evaluation order or key binding")
    match moved, beforeJobs World.probe [] 5 program with
    | true, .fuel | false, .unknown (.unansweredHostRef (.binding "WeakMap")) _ => pure ()
    | _, _ => throw (IO.userError "wrong five-tick checkpoint")
    for run in [runProgram World.probe [], Machine.runProgram World.probe []] do
      let .unknown (.unansweredHostRef (.binding "WeakMap")) t := run 128 program |
        throw (IO.userError "expected an unanswered WeakMap lookup")
      match moved, t.cellAt key with
      | true, some ⟨some (.obj _),false⟩ | false, some ⟨none,false⟩ => pure ()
      | _, _ => throw (IO.userError "wrong key initialization at WeakMap lookup")
  for run in [runProgram admitted [], Machine.runProgram admitted []] do
    let .ok () a := run 128 source | throw (IO.userError "promised source startup failed")
    for program in [plain, retained] do
      let .ok () b := run 128 program | throw (IO.userError "promised candidate startup failed")
      unless (StateMatch.state a b).isSome do throw (IO.userError "different promised final states")

/-- Pin the entry requests to the plain order. Retaining requests now offers
no different evaluation order, so the weak result reaches the batch caller. -/
private def weakWinner (s : GraphState) (moves : List MoveOperation) : IO Unit := do
  let rows := [("entry.mjs", ["key.mjs", "alias.mjs"])]
  let plain ← IO.ofExcept ((s.inspectBatch [] moves rows .checked false).mapError (·.reason))
  let kept ← IO.ofExcept ((s.inspectBatch [] moves rows .checked true).mapError (·.reason))
  unless !BatchSelection.retryGate .checked plain kept do throw (IO.userError "expected equal order")
  let motion ← IO.ofExcept ((s.observeBeforeMotion [] moves rows .checked false).mapError (·.reason))
  unless s.promises == [.ecmascript] do throw (IO.userError "unexpected WeakMap premises")
  unless (unitsOf motion.pair.before.linked).map (·.id) == [0,1,2,3] &&
      (unitsOf motion.pair.after.linked).map (·.id) == [1,0,2,3] do
    throw (IO.userError "expected only table and key to exchange")
  let some ⟨proof⟩ := WeakMapMachine.check motion.pair |
    throw (IO.userError "could not certify the declared WeakMap order")
  have _weak : Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds [.ecmascript])
      s.installed motion.candidate := proof
  let .ok .upToStop := motion.resume.get | throw (IO.userError "expected weak plain offer")
  let .error why := PairedComparison.certify s motion.pair motion.checkExports |
    throw (IO.userError "accepted unequal checkpoints")
  let op := Operation.batch moves rows .checked
  let next ← IO.ofExcept ((s.apply op []).mapError (·.reason))
  unless next.layout.strength == .upToStop && next.layout.moves == s.layout.moves ++ moves do
    throw (IO.userError "weak batch did not install")
  let ((preview, levels), refused) := applyKeepGoing (leveled (·.layout.strength) (·.apply · [])) (s, #[]) [op]
  unless refused.isEmpty && levels == #[some (.upToStop, moves)] &&
      preview.layout.moves == next.layout.moves do throw (IO.userError "lost weak operation in keep-going log")
  let link ← IO.ofExcept (checkLink s.installed)
  let reference := ReferenceRun.of link s.promises (display := s.startupDisplay)
  let .error msg := reference.strictSource next.layout.strength |
    throw (IO.userError "strict output accepted weak proof")
  unless msg == "startup requires all-outcomes equivalence; the final layout proves up-to-stop" do
    throw (IO.userError msg)
  IO.println s!"equal order: ordinary={next.layout.strength.label}; paired={why.reason}; strict={msg}"

private def check (blocked : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let source := if blocked then
    "const table = new WeakMap([]); const key = new WeakMap([]); const barrier = new WeakMap([]); const alias = (new WeakMap([]), table); export const pair = [key, alias, barrier];"
    else "const table = new WeakMap([]); const key = { id: 7 }; const alias = table; export const pair = [key, alias];"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let start ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let table ← IO.ofExcept ((start.apply (.move ⟨entry, "table.mjs", [0], .exact []⟩) []).mapError (·.reason))
  let s ← IO.ofExcept ((table.apply (.move ⟨entry, "key.mjs", [1], .exact []⟩) []).mapError (·.reason))
  let moves : List MoveOperation := [⟨entry, "alias.mjs", [if blocked then 3 else 2], .exact ["table.mjs"]⟩]
  let p ← IO.ofExcept ((s.inspectBatch [] moves [] .checked false).mapError (·.reason))
  let k ← IO.ofExcept ((s.inspectBatch [] moves [] .checked true).mapError (·.reason))
  unless BatchSelection.retryGate .checked p k do throw (IO.userError "expected a changed evaluation order")
  -- No call to apply for the batch: inspected_decision identifies its actual result.
  match blocked, p.resume.get, k.resume.get, BatchSelection.decision .checked p k with
  | false, .ok .upToStop, .ok .allOutcomes, .ok (true, .allOutcomes) =>
    let requests := fun (a : BatchAttempt s) => (a.program.find entry).map fun m => (m.imports.map (·.source)).eraseDups
    unless requests p == some ["key.mjs", "alias.mjs"] &&
        requests k == some ["table.mjs", "key.mjs", "alias.mjs"] do
      throw (IO.userError "selected the wrong entry requests")
    probe s.installed p.candidate k.candidate
    weakWinner s moves
  | true, .error plain, .error kept, .error both =>
    let ids := fun (r : Refusal) => r.scheduleFailure.map fun failure => failure.namedUnits.map (·.id)
    unless ids plain == some [0, 1] && ids kept == some [2, 3] &&
        both.reason == plain.reason && (both.retainedFailure.map (·.reason)) == some kept.reason do
      throw (IO.userError "lost a motion refusal")
  | _, _, _, _ => throw (IO.userError s!"unexpected selection (blocked={blocked})")

public def main : IO Unit := do
  check false
  check true
