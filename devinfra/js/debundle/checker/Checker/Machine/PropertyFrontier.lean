module

public import Checker.Machine.Frontier
public import Checker.Machine.PropertyFrame

public section

namespace Debundle.Checker.MachineProperty

open CoreJS CoreJS.LinkedBehavior MachineExchange ScheduleFrontier

def Frame.effect {s u} (x : Frame s u) : Effect :=
  some ⟨x.reads,[x.patch.key]⟩

/-- Each frame stays anchored at the original source cut. Only agreement
on that row's actual reads has to follow the permutation. -/
def Enabled (a : Action) (t : State w) : Prop :=
  ∃ s, ∃ x : Frame s a.unit, a.effect = x.effect ∧ Agree x.reads t s

private theorem Frame.ran {s u} (x : Frame s u) {t : State w}
    (agree : Agree x.reads t s) (n : Nat) :
    Machine.runUnits n [u] t =
      if n < x.threshold then .fuel else .ok () (x.patch.apply t) :=
  MachinePrefix.runCons u [] (x.replay t agree n)

private theorem Frame.ready {s a tail} (x : Frame s (Action.unit a))
    {t : State w} (effect : a.effect = x.effect) (agree : Agree x.reads t s)
    (rest : ReadyFor Enabled tail (x.patch.apply t)) :
    ReadyFor Enabled (a :: tail) t := by
  rw [ReadyFor]
  refine ⟨⟨s,x,effect,agree⟩, ?_⟩
  intro n z h
  rw [x.ran agree] at h
  split at h
  · contradiction
  cases h
  exact rest

theorem exchange {w} : ExchangeLaw (Enabled (w := w)) := by
  intro a b tail s free start
  rw [ReadyFor] at start
  obtain ⟨⟨sx,x,hx,ax⟩,afterX⟩ := start
  have more := afterX x.threshold _ (by rw [x.ran ax,ite_eq_right (Nat.lt_irrefl _)])
  rw [ReadyFor] at more
  obtain ⟨⟨sy,y,hy,ay⟩,afterY⟩ := more
  have last := afterY y.threshold _ (by rw [y.ran ay,ite_eq_right (Nat.lt_irrefl _)])
  rw [hx,hy] at free
  obtain ⟨_,_,left,right,reads,writes⟩ := free
  cases left
  cases right
  have diff := writes y.patch.key List.mem_cons_self
  have ne : x.patch.key ≠ y.patch.key := fun eq => diff.2 (by simp [eq])
  have by' := (Agree.across s x.patch (fun m => reads _ m List.mem_cons_self)).mp ay
  have bx := (Agree.across s y.patch diff.1).mpr ax
  have same := x.patch.commute y.patch s ne
  refine ⟨y.ready hy by' (x.ready hx bx (same ▸ last)),fun n => ?_⟩
  change Machine.runUnits n ([a.unit] ++ [b.unit]) s = Machine.runUnits n ([b.unit] ++ [a.unit]) s
  rw [append,append,M.bind_apply,M.bind_apply,x.ran ax,y.ran by']
  by_cases i : n < x.threshold <;> by_cases j : n < y.threshold <;>
    simp only [i,j,↓reduceIte] <;> first | rfl | simp [x.ran bx,y.ran ay,i,j,same]

structure Block (s : State World.probe) (us : List LinkedUnit) where
  actions : List Action
  units : execute actions = us
  ready : ∀ w d, ReadyFor Enabled actions (linkState w d s)

/-- Traverse source order once. Only the source state is advanced;
the proof of exchange covers every state reached in the target order. -/
def collect (s : State World.probe) : (us : List LinkedUnit) → Option (Block s us)
  | [] => some ⟨[],rfl,fun _ _ => by rw [ReadyFor]; trivial⟩
  | u :: us => do
    let x ← frame? s u
    let ys ← collect (x.patch.apply s) us
    return ⟨⟨u,x.effect⟩ :: ys.actions, by exact congrArg (u :: ·) ys.units, by
      intro w d
      refine x.ready rfl ⟨fun _ _ => rfl,fun _ _ _ => rfl⟩ ?_
      have eq : x.patch.apply (linkState w d s) = linkState w d (x.patch.apply s) := by
        cases x.patch <;> rfl
      rw [eq]
      exact ys.ready w d⟩

end Debundle.Checker.MachineProperty
end
