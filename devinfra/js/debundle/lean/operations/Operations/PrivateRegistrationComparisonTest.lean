module

import Operations.PrivateRegistrationFixture
import Operations.MachineDirectCall
import Operations.MachinePrivate
import Operations.InteractiveCall
import EsmSplit.CoreJS.CallIsolation
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.PrivateCall
import EsmSplit.CoreJS.StateMatch

/-! Keep the recursive terminal and nonterminal transfer checks alongside
the direct comparison to the actual machine sites on the same fixtures. -/

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.PrivateRegistrationFixture

private def moveIn (state : GraphState) (request : MoveOperation) : Except String GraphState :=
  (state.apply (.move request) []).mapError (·.reason)

private def extract (target : String) (units : List Nat) (importOrder : List String := []) :
    MoveOperation :=
  { source := "entry.mjs", target, units, importOrder := .exact importOrder }

private structure ReachedRegistration (p : Program) where
  site : TerminalCall
  rest : List LinkedUnit
  state : State World.probe
  hidden : Addr
  hit : Reaches p [] callFn 98 site.id (site.withRest callFn 96 rest) state

private def reachRegistration (p : Program) : IO (ReachedRegistration p) := do
  let linked ← IO.ofExcept (checkLink p)
  if root : linked.ready.region = 0 then
    match units : executableUnits linked with
    | first :: registration :: rest =>
      have start : AfterPrefix p [] callFn 96 (first :: registration :: rest) linked.ready := by
        rw [← units]
        exact .start linked root
      match init : directInitializer? linked.ready first with
      | none => throw (IO.userError "missing private initializer")
      | some setup =>
        match reply : setup.pending.invoke (callFn 98) { linked.ready with region := setup.id + 1 } with
        | .ok () next =>
          match found : directInitializer? next registration with
          | none => throw (IO.userError "missing registration")
          | some site =>
            have hit := (start.resume init reply).reaches found
            return ⟨site, rest, { next with region := site.id + 1 }, setup.result, hit⟩
        | _ => throw (IO.userError "private initializer stopped")
    | _ => throw (IO.userError "expected two initializers")
  else throw (IO.userError "link did not finish at root")

open SyntaxMatch in
private def sameRest : MatchEq (List LinkedUnit) :=
  listEq fun (i, st, env) (j, other, captured) => do
    let ⟨id⟩ ← scalarEq i j
    let ⟨stmt⟩ ← stmtEq st other
    let ⟨bindings⟩ ← scalarEq env captured
    return ⟨id ▸ stmt ▸ bindings ▸ rfl⟩

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

open MachinePrivate in
private def checkMachinePair {p q : Program} {a b : MachineSites.Cut World.probe 85 .lexical}
    (left : MachineSites.Reached p [] a) (right : MachineSites.Reached q [] b)
    (hidden : Addr) (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let isolated := CallIsolation.isolated a.atCall hidden [some a.result] a.callee [a.argument]
  if expose then
    if isolated then throw (IO.userError "machine accepted a callback capturing the private cell")
    return
  unless isolated do throw (IO.userError "machine rejected a hidden cell")
  let checked := checkPair hidden a b
  if suffix == "throw hidden;" then
    if checked.isOk then throw (IO.userError "machine accepted a private suffix read")
    return
  let ⟨pair⟩ ← IO.ofExcept checked
  let ⟨equal⟩ ← IO.ofExcept (InteractiveCall.checkReply b.production
    (replay hidden (.bool true) a.production))
  let valid : PLift (ReturnsTo a.result a.production) ← match ran : a.production with
    | .ok (.num 7) t => do
      if abrupt then throw (IO.userError "callback throw became a return")
      if bound : (t.cellAt a.result).isSome then pure ⟨by rw [ran]; exact bound⟩
      else throw (IO.userError "return lost the result cell")
    | .throw (.num 7) _ => do
      unless abrupt do throw (IO.userError "unexpected registration throw")
      pure ⟨by rw [ran]; trivial⟩
    | _ => throw (IO.userError "missing registration answer")
  let empty : PLift (NoJobs (a.resume a.production)) ← match ran : a.resume a.production with
    | .ok () t => do
      if clean : t.jobs.toList = [] then pure ⟨by rw [ran]; exact clean⟩
      else throw (IO.userError "unexpected jobs after registration")
    | .throw _ _ => pure ⟨by rw [ran]; trivial⟩
    | _ => throw (IO.userError "registration suffix stopped")
  have _program := pair.program left right (.bool true) equal valid.down empty.down
  pure ()

private def testPrivateCall (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix).installed
  let input ← privateProgram "on(read)" expose abrupt suffix
  let q := input.installed
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let links := (← IO.ofExcept (checkLinkedMove [] (← IO.ofExcept (checkProbePair q moved.layout.installed)))).orderedLinks
  let l ← reachRegistration p
  let r ← reachRegistration q
  unless l.rest.isEmpty == suffix.isEmpty do throw (IO.userError "lost executable suffix")
  let some ⟨changed⟩ := StateMatch.probe r.state (l.state.assign l.hidden (.bool true))
    | throw (IO.userError "expected exactly one private cell difference")
  let .ok (.bool false) _ := readCell l.hidden l.state | throw (IO.userError "missing private value")
  let roots := [some l.site.result]
  if ok : PrivateCall.isolated l.state l.hidden roots l.site.pending then
    if expose then throw (IO.userError "accepted a callback capturing the private cell")
    let some ⟨rest⟩ := sameRest r.rest l.rest | throw (IO.userError "changed suffix")
    if same : r.site.id = l.site.id ∧ r.site.callee = l.site.callee ∧
        r.site.argument = l.site.argument ∧ r.site.result = l.site.result then
      have right : Reaches moved.layout.installed [] callFn 98 l.site.id (l.site.withRest callFn 96 l.rest)
          (l.state.assign l.hidden (.bool true)) := by
        simpa only [TerminalCall.withRest, TerminalCall.pending, same.1, same.2.1,
            same.2.2.1, same.2.2.2, rest, changed] using links.openCall r.hit
      if allowed : l.rest.all (PrivateFrame.permits l.hidden.region) then
        if suffix == "throw hidden;" then throw (IO.userError "accepted a private read in the suffix")
        have _runs := PrivateCall.nonterminal l.hit right ok allowed
        match empty : l.rest with
        | [] =>
          have last : l.site.withRest (w := World.probe) callFn 96 l.rest = l.site.pending := by
            rw [empty, withRest_nil]
          have _both := PrivateCall.terminal (site := l.site) (last ▸ l.hit) (last ▸ right) ok
          pure ()
        | _ :: _ => pure ()
      else unless suffix == "throw hidden;" do throw (IO.userError "rejected public suffix")
    else throw (IO.userError "changed dispatch")
  else unless expose do throw (IO.userError "rejected an inaccessible cell")
  -- Re-run the private initializer on each actual layout before register(read).
  let pair ← IO.ofExcept (checkProbePair p moved.layout.installed)
  let ⟨before, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 1)
  let ⟨after, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after 85 1)
  have _programs := And.intro left.program right.program
  checkMachinePair left right l.hidden expose abrupt suffix
  let some _ := StateMatch.probe after.atCall (before.atCall.assign l.hidden (.bool true))
    | throw (IO.userError "the machine changed more than the private cell")
  for (program, flag, site) in [(p, false, before), (moved.layout.installed, true, after)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
    unless cell == l.site.result && site.result == cell && site.callee == l.site.callee &&
        site.argument == l.site.argument do throw (IO.userError "changed registration or public root")
    unless site.atCall.cellAt l.hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong private value at registration")

public def main : IO Unit :=
  forEachCase testPrivateCall
