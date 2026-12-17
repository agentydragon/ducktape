module

public import Operations.MachineRegExpReader
public import Operations.ReaderAudit
public import Operations.RegExpAudit

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {M : Middle} {s : State World.probe} {us vs : List LinkedUnit}

/-- Equal evaluator runs at the original fuel, including the interval
where the literal has completed but the reader or call has not. -/
theorem ReaderSwap.runs (swap : ReaderSwap ps M s us vs) (cost : Nat)
    (run : ∀ {r u t}, M r u t → ∀ w, HostPromise.Worlds ps w → ∀ d n,
      unitStep n u (linkState w d r) =
        if n < cost then .fuel else .ok .normal (linkState w d t)) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨a,b,c,x,y,z,l,m,r,q,t,rfl,rfl,first,mid,lit,moved,again,last⟩ := swap.rows
  intro w hw d n
  have left := lit.run hw d n
  have right := moved.run hw d n
  simp only [Bool.false_eq_true, ↓reduceIte] at left right
  rw [runUnits_cons_apply _ a [b,c], runUnits_cons_apply _ x [y,z], first.run w, right]
  by_cases early : n < 2
  · rw [ite_eq_left early, ite_eq_left (show n < 4 by omega)]
  rw [ite_eq_right early]
  change _ = runUnits n [y,z] (linkState w d r)
  rw [runUnits_cons_apply, again.run w]
  by_cases short : n < 4
  · simp only [short, ↓reduceIte]
  rw [ite_eq_right short, ite_eq_right short]
  change runUnits n [b,c] (linkState w d l) = runUnits n [z] (linkState w d q)
  rw [runUnits_cons_apply, runUnits_cons_apply _ z [], run mid w hw, run last w hw]
  by_cases low : n < cost
  · simp only [low, ↓reduceIte]
  rw [ite_eq_right low, ite_eq_right low]
  change runUnits n [c] (linkState w d m) = _
  rw [runUnits_cons_apply, left, ite_eq_right early]

theorem ReaderSwap.directRuns (swap : DirectReader ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs :=
  swap.runs 4 (fun step _ hw d n => step.run hw d n)

end EsmSplit.Approaches.Operations.MachineRegExp

end
