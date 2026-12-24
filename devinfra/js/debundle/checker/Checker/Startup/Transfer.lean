module

public import Checker.Exchange.Transfer
public import Checker.Graph.Trace

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {ps : List HostPromise}

/-- Reuse a saved schedule at every fuel in admitted worlds. An observation
proof only covers separately sufficient bounds and cannot supply this certificate. -/
def CheckedSchedule.checkedFor? (layout : CheckedSchedule ps p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  match layout.proof with
  | .ordered saved => MachineFamily.orderedFor? ps layout.pair saved
  | .certified family => some ⟨family.sameExports, fun w _ => family.before w⟩
  | .initial same => MachineFamily.initialFor? ps layout.pair same
  | .behavioral plan => plan.checkedFor?

/-- The strict CLI consumes admission and completion in this run's world
before examining the layout strength. Coverage is reported separately. -/
def ReferenceRun.strictSource (run : ReferenceRun ps p d w referenceFuel) (strength : Strength) :
    Except String (PLift (StartupCompletes ps p d w referenceFuel ∧ strength = .allOutcomes)) := do
  let ⟨completed⟩ ← run.certificate
  if exactLevel : strength = .allOutcomes then return ⟨completed, exactLevel⟩
  throw s!"startup requires all-outcomes equivalence; the final layout proves {strength.label}"

theorem ReferenceRun.strictSource_iff (run : ReferenceRun ps p d w referenceFuel) (strength : Strength) :
    (run.strictSource strength).isOk ↔ run.certificate.isOk ∧ strength = .allOutcomes := by
  cases cert : run.certificate <;> cases strength <;> simp [strictSource, cert, Except.isOk, Except.toBool, bind, Except.bind, pure, Except.pure, throw, MonadExceptOf.throw]

/-- One decision for the two consumers of the same installed schedule. The
bounded startup can succeed even when the saved family is absent. -/
structure StartupDecision (ps : List HostPromise) (p q : Program) (d : Display) (w : World) where
  atReference : Except String (PLift (StartupAt ps p q d w referenceFuel))
  publicationFamily : atReference.isOk = true →
    Except String (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q))

def CheckedSchedule.prepareStartup (layout : CheckedSchedule ps p q)
    (completed : StartupCompletes ps p d w referenceFuel) :
    layout.proof.strength = .allOutcomes → StartupDecision ps p q d w :=
  match layout.proof with
  | .ordered saved => fun _ =>
    ⟨completed.orderedAtReference layout.pair saved.machine, fun accepted => do
      have present : saved.machine.isSome = true := by
        cases h : saved.machine <;> simp_all [StartupCompletes.orderedAtReference, Except.isOk,
          Except.toBool, bind, pure, Except.pure, throw]
      let some ⟨family⟩ := MachineFamily.orderedFromWitness? ps layout.pair saved present
        | throw "cannot publish ordered layout: first machine tick not certified"
      return ⟨family⟩⟩
  | .certified family => fun _ =>
    ⟨.ok ⟨completed.transfer (family.before w d referenceFuel)⟩,
      fun _ => .ok ⟨family.sameExports, fun w _ => family.before w⟩⟩
  | .initial same => fun _ =>
    match MachineFamily.initialFor? ps layout.pair same with
    | some ⟨family⟩ =>
      ⟨.ok ⟨completed.transfer (family.before w completed.1 d referenceFuel)⟩, fun _ => .ok ⟨family⟩⟩
    | none =>
      ⟨.error "unresolved entry exports", fun _ => .error "unresolved entry exports"⟩
  | .behavioral plan => fun exactLevel =>
    let family := plan.family exactLevel
    ⟨.ok ⟨completed.transfer (family.before w completed.1 d referenceFuel)⟩, fun _ => .ok ⟨family⟩⟩

def checkStartupAt (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q) (level : layout.proof.strength = .allOutcomes) :=
  (layout.prepareStartup completed level).atReference

theorem checkStartupAt_ordered_iff (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q) (saved : OrderedPlacement p q) :
    (checkStartupAt completed ⟨pair, .ordered saved⟩ rfl).isOk ↔ saved.machine.isSome := by
  cases h : saved.machine <;> simp [checkStartupAt, CheckedSchedule.prepareStartup,
    StartupCompletes.orderedAtReference, h, Except.isOk, Except.toBool, pure, Except.pure, throw]

theorem publicationFamily_ordered_iff (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
    (accepted : (checkStartupAt completed ⟨pair, .ordered saved⟩ rfl).isOk = true) :
    ((CheckedSchedule.prepareStartup ⟨pair, .ordered saved⟩ completed rfl).publicationFamily accepted).isOk
      ↔ linkedStart pair = true := by
  cases h : linkedStart pair <;>
    simp [CheckedSchedule.prepareStartup, MachineFamily.orderedFromWitness?, h, Except.isOk, Except.toBool, pure, Except.pure, throw]

/-- For an exact exchange the same family supports both reference transfer
and publication, without another dynamic check. -/
theorem publicationFamily_behavioral (completed : StartupCompletes ps p d w referenceFuel)
    (pair : CheckedProbePair p q)
    (plan : ExchangePlan ps p q) (exactLevel : plan.strength = .allOutcomes) :
    ∃ accepted : (checkStartupAt completed ⟨pair, .behavioral plan⟩ exactLevel).isOk = true,
      ((CheckedSchedule.prepareStartup ⟨pair, .behavioral plan⟩ completed exactLevel).publicationFamily
        accepted).isOk = true :=
  ⟨rfl, rfl⟩

/-- A strict publication also requires an exact placement and a
completed reference run in the admitted world. -/
def checkStartup
    (completed : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p q)
    (exactLevel : layout.proof.strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let ⟨startup⟩ ← checkStartupAt completed layout exactLevel
  return ⟨⟨w, referenceFuel, startup⟩⟩

end Debundle.Checker

end
