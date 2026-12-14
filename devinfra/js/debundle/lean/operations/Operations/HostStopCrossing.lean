module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkedBehavior

public section

namespace EsmSplit.Approaches.Operations.HostStopCrossing

open CoreJS CoreJS.LinkedBehavior

inductive Initial where
  | tdz
  | undefined

/-- Only a present cell at the specified unresolved read counts. The original
must have exactly the expected initial state; the moved value must be an object. -/
def stoppedBinding {w : World} (initial : Initial) (name : String) (cell : Addr) : Res w Unit → Option Bool
  | .unknown (.unansweredHostRef (.binding key)) s => do
    guard (key == name)
    let binding ← s.cellAt cell
    match initial, binding.value with
    | .tdz, none | .undefined, some .undef => some false
    | _, some (.obj _) => some true
    | _, _ => none
  | _ => none

theorem notAllOutcomes {ps : List HostPromise} {w : World} {a b : Program}
    {initial : Initial} {display : Display} {fuel : Nat} {name : String} {cell : Addr}
    (hw : HostPromise.Worlds ps w)
    (before : stoppedBinding initial name cell (runProgram w display fuel a) = some false)
    (after : stoppedBinding initial name cell (runProgram w display fuel b) = some true) :
    ¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds ps) a b := by
  intro eq
  rw [eq w hw display fuel, after] at before
  contradiction

/-- A failed search makes no claim. Success refutes the full schedule
equivalence, independently of which exchanges the producer can prove. -/
def refute? {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (initial : Initial) (binding : String) (a b : Program) (exportName : String) (fuel : Nat) :
    Option (PLift (¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds ps) a b)) := do
  let cell ← (← exports w a).lookup exportName
  guard ((← exports w b).lookup exportName == some cell)
  if before : stoppedBinding initial binding cell (runProgram w [] fuel a) = some false then
    if after : stoppedBinding initial binding cell (runProgram w [] fuel b) = some true then
      return ⟨notAllOutcomes hw before after⟩
  none

end EsmSplit.Approaches.Operations.HostStopCrossing

end
