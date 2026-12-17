module

public import Operations.MachinePrivateObservation
import EsmSplit.CoreJS.MachineCallIsolation
import EsmSplit.CoreJS.StateMatch

public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.LinkedBehavior

def checkRegistration {p q : Program} {a b : MachineSites.Cut World.probe 85 .lexical}
    (layouts : CheckedProbePair p q) (left : MachineSites.Reached p [] a) (right : MachineSites.Reached q [] b)
    (hidden : Addr) (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let some roots := PrivateRoot.check layouts hidden | throw (IO.userError "private export or changed namespace")
  let some ⟨state⟩ := StateMatch.probe b.atCall (a.atCall.assign hidden (.bool true))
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
  have frame := (Machine.isolatedCallFrame ok (MachineSites.Kind.dispatch .lexical 85)).1
  let reply := a.production
  match reply with
  | .ok (.num 7) _ => if abrupt then throw (IO.userError "callback throw became a return")
  | .throw (.num 7) _ => unless abrupt do throw (IO.userError "unexpected registration throw")
  | _ => throw (IO.userError "missing registration answer")
  let empty : PLift (NoJobs (a.resume reply)) ← match ran : a.resume reply with
    | .ok () t => do
      if clean : t.jobs.toList = [] then pure ⟨by rw [ran]; exact clean⟩
      else throw (IO.userError "unexpected jobs after registration")
    | .throw _ _ => pure ⟨by rw [ran]; trivial⟩
    | _ => throw (IO.userError "registration suffix stopped")
  have _program := pair.observeFramed left right (.bool true) state frame allocated empty.down
  if unique : (roots.bindings.map Prod.fst).Nodup then
    have _names := exported roots unique (.bool true) (Machine.runProgram World.probe [] 100 p)
    pure ()
  else throw (IO.userError "duplicate entry names")

end EsmSplit.Approaches.Operations.MachinePrivate

end
