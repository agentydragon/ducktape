module

public import Operations.Machine.PrivateObservation
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.LinkedBehavior

def checkRegistration {w : World} [DecidableEq w.σ] {p q : Program} {a b : MachineSites.Cut w 85 .lexical}
    (layouts : CheckedProbePair p q) (left : MachineSites.Reached p [] a) (right : MachineSites.Reached q [] b)
    (hidden : Addr) (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let some roots := PrivateRoot.check layouts hidden | throw (IO.userError "private export or changed namespace")
  let some ⟨state⟩ := StateMatch.state b.atCall (a.atCall.assign hidden (.bool true))
    | throw (IO.userError "the machine changed more than the private cell")
  let isolated := CallIsolation.isolated a.atCall hidden (some a.result :: roots.roots) a.callee [a.argument]
  if expose then
    if isolated then throw (IO.userError "machine accepted a callback capturing the private cell")
    return
  let .isTrue ok := (inferInstance : Decidable (isolated = true))
    | throw (IO.userError "machine rejected a hidden cell")
  let checked := checkPair hidden a b
  if suffix == "throw hidden;" then
    if checked.isOk then throw (IO.userError "machine accepted a private suffix read")
    return
  let ⟨pair⟩ ← IO.ofExcept checked
  let .isTrue allocated := (inferInstance : Decidable ((a.atCall.cellAt a.result).isSome = true))
    | throw (IO.userError "missing registration result cell")
  let reply := a.production
  match reply with
  | .ok (.num 7) _ => if abrupt then throw (IO.userError "callback throw became a return")
  | .throw (.num 7) _ => unless abrupt do throw (IO.userError "unexpected registration throw")
  | _ => throw (IO.userError "missing registration answer")
  match ran : a.resume reply with
  | .ok () t =>
    let ⟨queue⟩ ← IO.ofExcept (Machine.CheckedQueue.check 100 hidden.region 100 t)
    have _program := pair.observeQueued left right (.bool true) state ok allocated ran queue
    pure ()
  | .throw _ _ =>
    -- A throw bypasses the checkpoint even if registration queued work.
    have frame := (Machine.isolatedCallFrame ok (MachineSites.Kind.dispatch .lexical 85)).1
    have _program := pair.observeFramed left right (.bool true) state frame allocated (by rw [ran]; trivial)
    pure ()
  | _ => throw (IO.userError "registration suffix stopped")
  if unique : (roots.bindings.map Prod.fst).Nodup then
    have _names := exported roots unique (.bool true) (Machine.runProgram w [] 100 p)
    pure ()
  else throw (IO.userError "duplicate entry names")

end EsmSplit.Approaches.Operations.MachinePrivate

end
