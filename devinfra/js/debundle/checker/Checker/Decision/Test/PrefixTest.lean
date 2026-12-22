module

import Checker.Decision.Prefix
import Checker.Machine.Family
import Checker.Schedule
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker
open DecisionWorld DecisionPrefix

private def spec : Spec := ⟨"register", "decide", "report", 7, "refused"⟩

private def split (text : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let values := "main/values.mjs"
  let cell := "main/cell.mjs"
  let batch := Operation.batch [⟨entry, values, [0, 2], .declared []⟩, ⟨entry, cell, [1, 3], .declared []⟩]
    [(entry, [values, cell])]
  let ops := [batch, .rename ⟨cell, "receive", "deliver"⟩]
  let state ← IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)
  let _ ← IO.ofExcept (MachineFamily.check state.installed state.layout.installed)
  return state

private def start (p : Program) (d : Display) (r : Reply) :
    Except String (MachineSites.Cursor p (world spec r) d 241) := do
  let link := (← checkLink p).forWorld (world spec r) d
  let index := (unitsOf link.linked).findIdx fun u => match u.stmt with
    | .decl .const "registered" _ => true
    | _ => false
  MachineSites.first link 241 index

-- Check the actual suffix and observer independently of the prefix check.
-- On refusal the observer runs at an explicit checkpoint after the throw.
private def exercise (dispatch : Dispatch spec 241) (p : Program) (d : Display) (r : Reply)
    (prior : Float) : IO (History spec) := do
  let a ← IO.ofExcept (DecisionPrefix.inspect dispatch 1 (← IO.ofExcept (start p d r)))
  let err := if r = .refuse then some (Val.str "refused") else none
  let expected := if r = .deny then Val.num 2 else Val.num 7
  let ⟨i, _⟩ ← IO.ofExcept (AwaitDelivery.inspect (world spec r) d 256 p (view spec r) err expected)
  unless a.prior == .num prior && decide (a.ids = i) do
    throw (IO.userError "wrong incoming value or different identities at delivery")
  return a.history

-- Keep the FIFO, handler address and all other heap rows fixed. The
-- observer must still report the live value when fulfillment resumes it.
private def checkObserver (grant refuse : History spec) : IO Unit := do
  let s := grant.decision.atCall
  let t := refuse.decision.atCall
  let handler := grant.ids.handler
  let some (.awaitContinuation [.exprStmt, .stmtsRest env body] promise false) :=
      (s.objAt handler).bind Obj.code | throw (IO.userError "missing paused observer")
  let [.expr (.call callee [.var _])] := body | throw (IO.userError "missing live report")
  unless (StateMatch.state s t).isSome do throw (IO.userError "same pending observer failed to match")
  let matchesChange (rest : List Stmt) (rejected : Bool) :=
    let code := Code.awaitContinuation [.exprStmt, .stmtsRest env rest] promise rejected
    let heap := s.heap.modify handler.region (·.modify handler.index fun o => {o with code := some code})
    (StateMatch.state {s with heap} t).isSome
  if matchesChange [.expr (.call callee [.num 0])] false then
    throw (IO.userError "accepted a stale report instead of a live read")
  if matchesChange body true then
    throw (IO.userError "accepted a rejection handler in the fulfillment job")

public def main (args : List String) : IO Unit := do
  let [source, early, dormant] := args | throw (IO.userError "expected the fixture and both mutations")
  let ⟨external⟩ ← IO.ofExcept (PublicIdentity.requireFact (worldFunction spec.decideName = none) "primitive")
  let dispatch := Dispatch.decide (s := spec) rfl external 241
  let graph ← split source
  let d := graph.startupDisplay
  let checkAll := fun (family : Reply → Program) =>
    DecisionPrefix.check (program := family) dispatch 1 (fun r => start (family r) d r)
  for p in [graph.installed, graph.layout.installed] do
    let ⟨shared⟩ ← IO.ofExcept (checkAll (fun _ => p))
    have _common := shared.beforeAnswer .deny .refuse
    for r in [Reply.grant, .deny, .refuse] do
      let _ ← exercise dispatch p d r 0
  let p := graph.layout.installed
  let reject := fun (r : Reply) (q : Program) => do
    unless checkAll (fun x => if x = r then q else p) matches .error "siblings diverged before their choice" do
      throw (IO.userError "expected individually valid branches with incompatible prefixes")
  -- The real callback overwrites the earlier write, hiding it at return.
  let changed := (← split early).layout.installed
  let grant ← exercise dispatch p d .grant 0
  let deny ← exercise dispatch changed d .deny 1
  unless (StateMatch.state grant.returned deny.returned).isSome do
    throw (IO.userError "the overwritten write should be invisible after reentry")
  reject .deny changed
  -- Refusal skips the entire altered suffix. The choice still has to be
  -- made with the same continuation in hand.
  let skipped := (← split dormant).layout.installed
  let refuse ← exercise dispatch skipped d .refuse 0
  checkObserver grant refuse
  unless (StateMatch.state grant.returned refuse.returned).isSome &&
      (SyntaxMatch.listEq ReplyTree.unitEq grant.decision.rest refuse.decision.rest).isNone do
    throw (IO.userError "expected only the suspended suffix to differ at the decision")
  reject .refuse skipped
