module

public import Operations.MachineRegExpReader
public import Operations.ReaderAudit
public import Operations.RegExpAudit

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {M : Middle} {s : State World.probe} {us vs : List LinkedUnit}

/-- Below the threshold the evaluator exhausts; from it onward the linked rows
finish in the same certified post-state. -/
abbrev AtCost {w : World} (rows : List LinkedUnit) (s t : State w) (ticks : Nat) : Prop :=
  ∀ fuel, runUnits fuel rows s = if fuel < ticks then .fuel else .ok () t

theorem ReaderSwap.timing (swap : ReaderSwap ps M s us vs) (cost : Nat)
    (run : ∀ {r u t}, M r u t → ∀ w, HostPromise.Worlds ps w → ∀ d n,
      unitStep n u (linkState w d r) =
        if n < cost then .fuel else .ok .normal (linkState w d t)) :
    ∃ t, ∀ w, HostPromise.Worlds ps w → ∀ d,
      AtCost us (linkState w d s) (linkState w d t) (max 4 cost) ∧
      AtCost vs (linkState w d s) (linkState w d t) (max 4 cost) := by
  obtain ⟨a,b,c,x,y,z,l,m,r,q,t,rfl,rfl,first,mid,lit,moved,again,last⟩ := swap.rows
  refine ⟨t, fun w hw d => ⟨fun n => ?_, fun n => ?_⟩⟩
  · simpa only [Bool.false_eq_true, if_false, show max 4 (max cost 2) = max 4 cost by omega] using
      runUnits_atCost_cons (first.run w d n) (runUnits_atCost_pair (run mid w hw d n) (lit.run hw d n))
  · simpa only [Bool.false_eq_true, if_false, show max 2 (max 4 cost) = max 4 cost by omega] using
      runUnits_atCost_cons (moved.run hw d n) (runUnits_atCost_pair (again.run w d n) (run last w hw d n))

theorem ReaderSwap.runs (swap : ReaderSwap ps M s us vs) (cost : Nat)
    (run : ∀ {r u t}, M r u t → ∀ w, HostPromise.Worlds ps w → ∀ d n,
      unitStep n u (linkState w d r) =
        if n < cost then .fuel else .ok .normal (linkState w d t)) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨_, timing⟩ := swap.timing cost run
  intro w hw d n
  exact ((timing w hw d).1 n).trans ((timing w hw d).2 n).symm

theorem ReaderSwap.directRuns (swap : DirectReader ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs :=
  swap.runs 4 (fun step _ hw d n => step.run hw d n)

end EsmSplit.Approaches.Operations.MachineRegExp

end
