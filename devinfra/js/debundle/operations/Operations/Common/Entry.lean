module

public import Operations.AdmittedCaptureCut
public import Operations.LiteralView
public import Operations.Common.Prefix
public import Operations.Projected.Suffix
public import Operations.Reached.CallInterval

public section

namespace EsmSplit.Approaches.Operations.CommonValidator

open CoreJS CoreJS.LinkedBehavior

/-- Pick the source summary from the actual linked syntax after alignment.
Both producers must finish the same checked plan; neither may retry a refusal. -/
def choose {pair : CheckedProbePair p q} (prep : ScalarSchedule.PreparedSlots pair) :
    Except String (View pair) :=
  LiteralView.choose prep fun _ => do
    let cut := ProjectedSuffix.split prep.index.sourceKeys.toList prep.index.targetKeys.toList
    let n := cut.left.length
    let row := slotRow prep
    -- A named call in the common tail is a barrier, not the moved call.
    for i in [:n] do
      if let .decl .const _ (.call (.var _) []) := (row i).stmt then
        return ReachedCallInterval.prepareAt prep i
    return arithmeticPrefix prep n

def check (pair : CheckedProbePair p q) : Except String (Result p q) :=
  checkView pair choose

def checkDetailed (pair : CheckedProbePair p q) : Except ScheduleFrontier.ScheduleIndex.Failure (Result p q) :=
  checkViewDetailed pair choose

theorem checkDetailed_sound {pair : CheckedProbePair p q} {msg b}
    (failed : checkDetailed pair = .error (.conflict msg b)) :
    ∃ prep v, ScalarSchedule.prepare pair = .ok prep ∧ choose prep = .ok v ∧ v.Valid b :=
  checkViewDetailed_sound failed

theorem checkDetailed_erase (pair : CheckedProbePair p q) :
    (checkDetailed pair).mapError ScheduleFrontier.ScheduleIndex.Failure.erase = check pair :=
  checkViewDetailed_erase pair choose

/-- Only a leading transposition can use the two-capture law. Match dense
source slots, not occurrence IDs. Inapplicability is decided before scanning. -/
def chooseFor (ps : List HostPromise) {pair : CheckedProbePair p q}
    (prep : ScalarSchedule.PreparedSlots pair) : Except String (ViewFor ps pair) := do
  if let 1 :: 0 :: tail := prep.index.target then
    if tail == List.range' 2 tail.length then
      if let .ok view := AdmittedCaptureCut.leading ps prep then return view
  return .ordinary (← choose prep)

/-- Use the caller's effective promises for both the captures and the result. -/
def checkFor (ps : List HostPromise) (pair : CheckedProbePair p q) : Except String (ResultFor ps p q) :=
  checkViewFor ps pair (chooseFor ps)

theorem readyOfCheckFor {ps : List HostPromise} {pair : CheckedProbePair p q} {r}
    (hit : checkFor ps pair = .ok r) : pair.before.ready = pair.after.ready := by
  unfold checkFor at hit
  exact readyOfViewFor hit

/-- Recover alignment from this check's success; the proof is erased. -/
theorem readyOfCheck {pair : CheckedProbePair p q} {r} (hit : check pair = .ok r) :
    pair.before.ready = pair.after.ready := by
  unfold check at hit
  exact readyOfView hit

end EsmSplit.Approaches.Operations.CommonValidator

end
