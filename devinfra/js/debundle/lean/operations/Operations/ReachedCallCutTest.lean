module

import Operations.Graph
import Operations.ReachedCallGuard
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

open ScheduleFrontier ReachedCallEffects ReachedCallGuard

private def slots (snap mark call : Effect) : Nat → Effect
  | 2 => snap
  | 3 => mark
  | 4 => call
  | _ => none

private def witness {table : Nat → Effect} {idx : ScheduleIndex} (ok : idx.validate table = true)
    (i : Nat) : Except String (PLift (Independent (table i) (table 4))) := do
  let .isTrue order := (inferInstance : Decidable ([i,4].Sublist idx.source)) | throw "wrong source slots"
  let .isTrue inv := (inferInstance : Decidable (idx.rank 4 < idx.rank i)) | throw "not a target inversion"
  return ⟨crossing ok order inv⟩

/-- Supply actual addresses to the existing index. The common seed and hoist
remain barriers. A successful inversion returns the guard used by the proof. -/
private def indexedCut (s : State World.probe) (seed hoist snap mark call : LinkedUnit)
    (writes : Bool) : Except String Unit := do
  let (ci,.decl .const x (.call (.var f) []), env) := call | throw "unexpected call"
  let (mi,.decl .const y rhs, mEnv) := mark | throw "unexpected marker"
  let (si,.decl .const z expr, sEnv) := snap | throw "unexpected snapshot"
  let some marker := MachineIntrinsicBudget.capture? [] s mEnv y rhs .const | throw "unreached marker"
  let some snapshot := MachineIntrinsicBudget.capture? [] s sEnv z expr .const | throw "unreached snapshot"
  let some ⟨v, lit⟩ := rhs.literalValue?.attach | throw "nonliteral marker"
  let .isTrue empty := decEq marker.source.cells [] | throw "literal read a cell"
  let src := [seed.id, hoist.id, si, mi, ci]
  let safe := ScheduleIndex.ofKeys src [seed.id, hoist.id, si, ci, mi]
  let early := ScheduleIndex.ofKeys src [seed.id, hoist.id, ci, si, mi]
  let some r := SharedPrefix.resolve? sEnv z expr | throw "unexpected lexical snapshot"
  let some ⟨b, done⟩ := MachineDeclaration.lexicalBudget? s si (kind := .const) (by decide) r |
    throw "no reached snapshot budget"
  have _steps := peerRuns (kind := .const) (by decide) done
  let .isTrue keepMark := (inferInstance : Decidable (r.dest ∉ marker.dest :: marker.source.cells)) |
    throw "snapshot overwrites marker inputs"
  let p := carryPeer marker (afterPeer done keepMark marker.dest).bindings

  if let some h := Writer.check? s ci env f x then
    unless writes do throw "classified reader as writer"
    let table := slots (peerEffects snapshot) (peerEffects marker) h.effects
    let .isTrue read := (inferInstance : Decidable (h.call.cell ∈ snapshot.source.cells)) |
      throw "snapshot did not read the captured counter"
    if ok : early.validate table = true then
      let ⟨ind⟩ ← witness ok 2
      return (writerSnapshot h read ind).elim
    let .isTrue ok := decEq (safe.validate table) true | throw "index blocked independent writer"
    let ⟨ind⟩ ← witness ok 3
    have guard : Independent (effect [] [marker.dest]) h.effects := by
      change Independent (peerEffects marker) h.effects at ind
      simpa [peerEffects, empty] using ind
    let .isTrue keep := (inferInstance : Decidable (r.dest ∉ [h.src,h.call.cell])) |
      throw "snapshot overwrites writer inputs"
    let held := afterPeer done keep h.call.fn
    let later := carryWriter h held
    have cert := writer (j := mi) later p.bound lit guard
    have _both := fun fuel => ReachedCallCut.pair cert rfl rfl (w := World.probe) (d := []) rfl fuel
  else
    if writes then throw "lost reached writer"
    let some c := SharedPrefix.callee? s env f | throw "unrecognized reader"
    let some ⟨dest, bound⟩ := (env.vars.lookup x).attach | throw "missing result"
    let .isTrue different := (inferInstance : Decidable (c.src ≠ dest)) | throw "dispatch aliases result"
    let table := slots (peerEffects snapshot) (peerEffects marker) (readerEffects c dest)
    let .isTrue ok := decEq (early.validate table) true | throw "index blocked independent reader"
    let ⟨isnap⟩ ← witness ok 2
    let ⟨im⟩ ← witness ok 3
    have a := reader (i := ci) (j := si) c bound different snapshot isnap
    have _s := fun fuel => ReachedCallCut.pair a rfl rfl (w := World.probe) (d := []) rfl fuel
    let .isTrue keep := (inferInstance : Decidable (r.dest ∉ c.src :: c.summary.cells)) |
      throw "snapshot overwrites reader inputs"
    let later := carryReader c (afterPeer done keep c.fn)
    have m := reader (i := ci) (j := mi) later bound different p im
    have _m := fun fuel => ReachedCallCut.pair m rfl rfl (w := World.probe) (d := []) rfl fuel

    -- Change just the linked marker destination. The original closure object
    -- still exists, but the actual dispatch cell now contains a number.
    let redirect : LinkedUnit := (mi, .decl .const y rhs, {mEnv with vars := (y,c.src) :: mEnv.vars})
    have _invalid := dispatchChanged (heapFn := c.fn) (rest := c.summary.cells) 1 c.cell
    for run in [runUnits 128, Machine.runUnits 128] do
      let .ok () changed := run [redirect] s | throw "redirected declaration failed"
      unless (changed.cellAt c.src).bind Binding.value == some (.num 1) do throw "dispatch unchanged"
      let .throw _ _ := run [callRow ci env f x] changed | throw "call retained the stale dispatch"

private def check (path : String) (writes : Bool) : IO Unit := do
  let src ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile path))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" src.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let l ← IO.ofExcept (checkLink graph.installed)
  let [seed, hoist, snapshot, marker, answer] := unitsOf l.linked
    | throw (IO.userError "expected five source occurrences")
  -- The saved prefix checks the counter initialization and snapshot for
  -- every fuel, independently of the concrete cut used in the alias control.
  let left := [seed, hoist, snapshot, marker, answer]
  let right := [seed, hoist, snapshot, answer, marker]
  let some ⟨whole⟩ := ConstantCallPlacement.exchanged? l.ready (OrderedMachine.activeRows left)
      (OrderedMachine.activeRows right) | throw (IO.userError "lost the full prefix exchange")
  let .isTrue root := decEq l.ready.region 0 | throw (IO.userError "expected linked root")
  let .isTrue start := decEq (OrderedMachine.sameStart left right) true | throw (IO.userError "different start")
  have _schedule := ReachedCallCut.full (a := seed) (us := [hoist,snapshot,marker,answer])
    (b := seed) (vs := [hoist,snapshot,answer,marker]) root whole start
  let pre := [seed, hoist, snapshot]
  let .ok () cut := Machine.runUnits 128 pre l.ready | throw (IO.userError "unreached call")
  let .ok () ecut := runUnits 128 pre l.ready | throw (IO.userError "unreached evaluator cut")
  let some ⟨_⟩ := StateMatch.probe ecut cut | throw (IO.userError "different reached stores")
  let .ok () earlier := Machine.runUnits 128 [seed,hoist] l.ready | throw (IO.userError "unreached snapshot")
  IO.ofExcept (indexedCut earlier seed hoist snapshot marker answer writes)
  if !writes then return

  -- Keep the closure, body and result fixed. Redirect only the marker's
  -- destination into the live captured counter. Both executions complete.
  let .decl _ calls _ := seed.stmt | throw (IO.userError "missing counter")
  let some cell := seed.env.vars.lookup calls | throw (IO.userError "missing counter cell")
  let .decl .const name _ := marker.stmt | throw (IO.userError "missing marker")
  let alias : LinkedUnit := (marker.id, marker.stmt, {marker.env with vars := (name,cell) :: marker.env.vars})
  if (ConstantCallPlacement.exchanged? cut [alias,answer] [answer,alias]).isSome then
    throw (IO.userError "crossed a captured write")
  for run in [runUnits 128, Machine.runUnits 128] do
    let .ok () first := run [alias,answer] cut | throw (IO.userError "marker-first refused")
    let .ok () last := run [answer,alias] cut | throw (IO.userError "call-first refused")
    unless (first.cellAt cell).bind Binding.value == some (.num 2) &&
        (last.cellAt cell).bind Binding.value == some (.num 1) do
      throw (IO.userError "expected the two different captured counter values")


public def main (args : List String) : IO Unit := do
  let [reader, writer] := args | throw (IO.userError "expected captured reader and writer fixtures")
  check reader false
  check writer true
