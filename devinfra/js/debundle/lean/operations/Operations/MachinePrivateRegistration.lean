module

public import Operations.MachinePrivateObservation
import Operations.InteractiveCall
import EsmSplit.CoreJS.CallIsolation

public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.LinkedBehavior

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

def checkRegistration {p q : Program} {a b : MachineSites.Cut World.probe 85 .lexical}
    (layouts : CheckedProbePair p q) (left : MachineSites.Reached p [] a) (right : MachineSites.Reached q [] b)
    (hidden : Addr) (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let some roots := PrivateRoot.check layouts hidden | throw (IO.userError "private export or changed namespace")
  let isolated := CallIsolation.isolated a.atCall hidden (some a.result :: roots.roots) a.callee [a.argument]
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
  let kept : PLift (a.production.StateOutcome fun t => t.cellAt hidden = a.atCall.cellAt hidden) ←
    match ran : a.production with
    | .ok _ t => do
      if unchanged : t.cellAt hidden = a.atCall.cellAt hidden then pure ⟨by rw [ran]; exact unchanged⟩
      else throw (IO.userError "callback changed the private cell")
    | .throw _ t => do
      if unchanged : t.cellAt hidden = a.atCall.cellAt hidden then pure ⟨by rw [ran]; exact unchanged⟩
      else throw (IO.userError "callback changed the private cell before throwing")
    | _ => throw (IO.userError "callback did not answer")
  have _program := pair.observe left right (.bool true) equal valid.down empty.down kept.down
  if unique : (roots.bindings.map Prod.fst).Nodup then
    have _names := exported roots unique (.bool true) (Machine.runProgram World.probe [] 100 p)
    pure ()
  else throw (IO.userError "duplicate entry names")

end EsmSplit.Approaches.Operations.MachinePrivate

end
