module

import Checker.Test.Fixtures.ScriptReplay
import Checker.Graph
import Checker.LinkedExchange
import EsmSplit.CoreJS.Modules.CheckedLink
import EsmSplit.CoreJS.Run
import NativeJs.Input

open Debundle.Request

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

private def replyWorld (throwReply : Bool) : World where
  σ := List Bool
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "prepare", state => some (.identity "prepare", state)
    | .binding "oracle", state => some (.identity "oracle", state)
    | _, _ => none
  talk := fun
    | .host "prepare" (.prim .undef) [] false, state =>
      (.done (.prim (.bool false)), state ++ [false])
    | .host "oracle" (.prim .undef) [.handle k] false, state =>
      if throwReply then (.throw (.prim (.str "oracle failed")), state ++ [true])
      else (.call (.handle k) (.prim .undef) [], state ++ [true])
    | .value (.prim (.bool _)), state => (.done (.prim (.bool true)), state)
    | .threw _, state =>
      if throwReply then (.throw (.prim (.str "oracle failed")), state ++ [true])
      else (.done (.prim (.bool true)), state ++ [false])
    | _, state => (.unknown "unexpected initializer conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private def sourceText (callbackReadsMovedVar : Bool) : String :=
  "export let live = prepare(); " ++
    (if callbackReadsMovedVar then
      "function update() { live = moved; return true; } "
    else
      "function update() { live = true; return true; } ") ++
    "export const result = oracle(update); var moved = undefined; export const seen = live;"

private def moveVar (graph : GraphState) : Operation :=
  .move ⟨graph.entry, "moved.mjs", [3], .exact []⟩

private def checkReply (throwReply : Bool) (graph moved : GraphState) : IO Unit := do
  let world := replyWorld throwReply
  match moved.layout.proof with
  | .ordered _ | .initial _ | .certified _ | .behavioral (.machine _) | .behavioral (.conditional ..) => pure ()
  | .behavioral .. => throw (IO.userError "the undefined var move lost all-outcome exactness")
  let original := Machine.runProgram world [] 80 graph.installed
  let candidate := Machine.runProgram world [] 80 moved.layout.installed
  match original, candidate with
  | .ok () originalFinal, .ok () candidateFinal =>
    let originalTrace : List Bool := originalFinal.world.state
    let candidateTrace : List Bool := candidateFinal.world.state
    unless originalTrace == candidateTrace do
      throw (IO.userError "the moved graph changed the normal host dialogue")
  | .throw (.str "oracle failed") originalFinal, .throw (.str "oracle failed") candidateFinal =>
    let originalTrace : List Bool := originalFinal.world.state
    let candidateTrace : List Bool := candidateFinal.world.state
    unless originalTrace == candidateTrace do
      throw (IO.userError "the moved graph changed the throwing host dialogue")
  | _, _ => throw (IO.userError "the moved graph changed the host completion kind")
  let movedLink ← IO.ofExcept (checkLink moved.layout.installed)
  let movedLinked := movedLink.forWorld world []
  let some (_, cells) := movedLinked.linked.find? (fun (m, _) => m.name == moved.layout.installed.entry)
    | throw (IO.userError "missing moved entry")
  let some live := cells.vars.lookup "live" | throw (IO.userError "missing live binding")
  let some result := cells.vars.lookup "result" | throw (IO.userError "missing result binding")
  let some seen := cells.vars.lookup "seen" | throw (IO.userError "missing suffix binding")
  match throwReply, candidate with
  | false, .ok () final =>
    let hostState : List Bool := final.world.state
    unless hostState == [false, true] do
      throw (IO.userError s!"the normal host trace was {reprStr hostState}")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the normal callback did not leave live true")
    unless final.cellAt result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal reply did not initialize result")
    unless final.cellAt seen == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal suffix did not observe live true")
  | true, .throw (.str "oracle failed") final =>
    let hostState : List Bool := final.world.state
    unless hostState == [false, true] do
      throw (IO.userError s!"the throwing host trace was {reprStr hostState}")
    unless final.cellAt live == some ⟨some (.bool false), true⟩ do
      throw (IO.userError "the host throw ran the callback before throwing")
    unless final.cellAt result == some ⟨none, false⟩ && final.cellAt seen == some ⟨none, false⟩ do
      throw (IO.userError "the throwing reply initialized the result or ran the suffix")
  | _, _ => throw (IO.userError "the moved graph reached the wrong host-reply completion")

def test : IO Unit := do
  let positive ← parseGraph (sourceText false)
  match positive.apply (moveVar positive) [] with
  | .error why => throw (IO.userError s!"independent undefined var move refused: {why.reason}")
  | .ok moved =>
    checkReply false positive moved
    checkReply true positive moved

  let negative ← parseGraph (sourceText true)
  match negative.apply (moveVar negative) [] with
  | .error why =>
    unless why.reason.contains "cannot exchange units 2 and 3" do
      throw (IO.userError s!"unexpected callback-read refusal: {why.reason}")
  | .ok _ => throw (IO.userError "the checker moved a var read by a reentrant callback")

namespace CallChain

private def replyWorld (throwReply : Bool) : World where
  σ := Nat × List String
  init := (0, [])
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "oracle", state => some (.identity "oracle", state)
    | _, _ => none
  talk := fun
    | .host "oracle" (.prim .undef) [.handle k] false, (calls, trace) =>
      let next := calls + 1
      if throwReply && next == 2 then
        (.throw (.prim (.str "middle failed")), (next, trace ++ ["middle-throw"]))
      else
        (.call (.handle k) (.prim .undef) [], (next, trace ++ [s!"call-{next}"]))
    | .value (.prim (.bool value)), state => (.done (.prim (.bool value)), state)
    | .threw _, state => (.throw (.prim (.str "callback failed")), state)
    | _, state => (.unknown "unexpected initializer conversation", state)

private def sourceText (middleCallbackReadsMovedVar : Bool) : String :=
  "export let live = false; " ++
    "export let prefix = false; " ++
    "function first() { prefix = true; live = true; return live; } " ++
    (if middleCallbackReadsMovedVar then
      "function middle() { live = moved; return live; } "
    else
      "function middle() { live = false; return live; } ") ++
    "function last() { live = true; return live; } " ++
    "export const firstResult = oracle(first); export const middleResult = oracle(middle); " ++
    "export const lastResult = oracle(last); var moved = undefined; export const seen = live;"

private def moveVar (graph : GraphState) : Operation :=
  .move ⟨graph.entry, "moved.mjs", [8], .exact []⟩

private def checkGroupedDirections (graph : GraphState) : IO Unit := do
  let linked ← IO.ofExcept (checkLink graph.installed)
  let units := (unitsOf linked.linked).filter fun u => !u.stmt.inert
  let some pivot := units.find? fun unit =>
      match unit.stmt with
      | .decl .var "moved" .undef => true
      | _ => false
    | throw (IO.userError "missing moved var initializer")
  -- Check every adjacent position in both directions, including the unchanged suffix.
  let check := fun (ready : State World.probe) (before after : List LinkedUnit) (expected : Nat) => do
    for (left, right) in [(before, after), (after, before)] do
      let some plan := ExchangeScript.scriptFor left right | throw (IO.userError "missing reset script")
      unless plan.length == expected do
        throw (IO.userError s!"expected {expected} crossings, got {plan.length}")
      if let .error why := MachineExchange.checkStepsFor (LinkedExchange.step? ready) left right (some plan) then
        throw (IO.userError s!"reset exchange refused: {why.reason}")
  -- The surrounding calls must not be swallowed into the exchange.
  let surrounded ← parseGraph ("const front = oracle(first); " ++ sourceText false ++ " const back = oracle(last);")
  let outer ← IO.ofExcept (checkLink surrounded.installed)
  let schedule := (unitsOf outer.linked).filter fun u => !u.stmt.inert
  let [front, live, flag, first, middle, last, moved, seen, back] := schedule |
    throw (IO.userError "unexpected executable schedule")
  let reordered := [front, live, flag, moved, first, middle, last, seen, back]
  -- A script may stop after one call even when two more calls precede it.
  check outer.ready schedule [front, live, flag, first, middle, moved, last, seen, back] 1
  check outer.ready schedule reordered 3
  -- After the three-position group, two effectful calls are adjacent.
  -- The refusal must name that reached pair before the invalid final index.
  for (left, right, script) in [(schedule, reordered, [5,4,3,4,99]), (reordered, schedule, [3,4,5,3,99])] do
    let .error why := MachineExchange.checkStepsFor (LinkedExchange.step? outer.ready) left right (some script)
      | throw (IO.userError "accepted a reordered pair of host calls")
    unless why.units == [first.id, middle.id] &&
        why.reason == s!"move changes executable source order: cannot exchange units {first.id} and {middle.id}" do
      throw (IO.userError s!"lost the first refusal after a grouped exchange: {why.reason}")
  -- Move across the two initializers as well, retaining the suffix.
  let earlier := pivot :: units.filter (·.id != pivot.id)
  check linked.ready units earlier 5

private def checkReply (throwReply : Bool) (graph moved : GraphState) : IO Unit := do
  let world := replyWorld throwReply
  match moved.layout.proof with
  | .ordered _ | .initial _ | .certified _ | .behavioral (.machine _) | .behavioral (.conditional ..) => pure ()
  | .behavioral .. => throw (IO.userError "the undefined var move lost all-outcome exactness")
  let original := Machine.runProgram world [] 80 graph.installed
  let candidate := Machine.runProgram world [] 80 moved.layout.installed
  match original, candidate with
  | .ok () originalFinal, .ok () candidateFinal =>
    let originalTrace : List String := originalFinal.world.state.2
    let candidateTrace : List String := candidateFinal.world.state.2
    unless originalTrace == candidateTrace do
      throw (IO.userError "the moved graph changed the normal host dialogue")
  | .throw (.str "middle failed") originalFinal, .throw (.str "middle failed") candidateFinal =>
    let originalTrace : List String := originalFinal.world.state.2
    let candidateTrace : List String := candidateFinal.world.state.2
    unless originalTrace == candidateTrace do
      throw (IO.userError "the moved graph changed the throwing host dialogue")
  | _, _ => throw (IO.userError "the moved graph changed the host completion kind")
  let movedLink ← IO.ofExcept (checkLink moved.layout.installed)
  let movedLinked := movedLink.forWorld world []
  let some (_, cells) := movedLinked.linked.find? (fun (m, _) => m.name == moved.layout.installed.entry)
    | throw (IO.userError "missing moved entry")
  let some live := cells.vars.lookup "live" | throw (IO.userError "missing live binding")
  let some firstResult := cells.vars.lookup "firstResult" | throw (IO.userError "missing first result binding")
  let some middleResult := cells.vars.lookup "middleResult" | throw (IO.userError "missing middle result binding")
  let some lastResult := cells.vars.lookup "lastResult" | throw (IO.userError "missing last result binding")
  let some prefixCell := cells.vars.lookup "prefix" | throw (IO.userError "missing effectful prefix binding")
  let some seen := cells.vars.lookup "seen" | throw (IO.userError "missing suffix binding")
  match throwReply, candidate with
  | false, .ok () final =>
    let hostState : Nat × List String := final.world.state
    unless hostState.1 == 3 && hostState.2 == ["call-1", "call-2", "call-3"] do
      throw (IO.userError s!"the normal host trace was {reprStr hostState}")
    unless final.cellAt prefixCell == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the effectful prefix did not run before the call chain")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the last callback did not leave live true")
    unless final.cellAt firstResult == some ⟨some (.bool true), false⟩ &&
        final.cellAt middleResult == some ⟨some (.bool false), false⟩ &&
        final.cellAt lastResult == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the three callback results changed order or value")
    unless final.cellAt seen == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal suffix did not observe both callback effects")
  | true, .throw (.str "middle failed") final =>
    let hostState : Nat × List String := final.world.state
    unless hostState.1 == 2 && hostState.2 == ["call-1", "middle-throw"] do
      throw (IO.userError s!"the throwing host trace was {reprStr hostState}")
    unless final.cellAt prefixCell == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the effectful prefix was lost before the middle throw")
    unless final.cellAt live == some ⟨some (.bool true), true⟩ do
      throw (IO.userError "the first callback did not remain visible at the second-call throw")
    unless final.cellAt firstResult == some ⟨some (.bool true), false⟩ &&
        final.cellAt middleResult == some ⟨none, false⟩ &&
        final.cellAt lastResult == some ⟨none, false⟩ && final.cellAt seen == some ⟨none, false⟩ do
      throw (IO.userError "the middle-call throw lost its first result or ran the skipped suffix")
  | _, _ => throw (IO.userError "the moved graph reached the wrong host-reply completion")

def test : IO Unit := do
  let positive ← parseGraph (sourceText false)
  checkGroupedDirections positive
  match positive.apply (moveVar positive) [] with
  | .error why => throw (IO.userError s!"independent undefined var move refused: {why.reason}")
  | .ok moved =>
    checkReply false positive moved
    checkReply true positive moved

  let negative ← parseGraph (sourceText true)
  match negative.apply (moveVar negative) [] with
  | .error why =>
    unless why.reason.contains "cannot exchange units" do
      throw (IO.userError s!"unexpected callback-read refusal: {why.reason}")
  | .ok _ => throw (IO.userError "the checker moved a var read by a reentrant callback")

end CallChain

end Debundle.Checker

public def main : IO Unit := do
  Debundle.Checker.test
  Debundle.Checker.CallChain.test
