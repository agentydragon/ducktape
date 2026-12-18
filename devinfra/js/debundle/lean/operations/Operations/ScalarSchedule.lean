module

public import Operations.AlignedScalarRows
public import Operations.ProjectedSchedule
public import Operations.ScalarFrames

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarSchedule

open CoreJS CoreJS.LinkedBehavior SemanticCut ScheduleFrontier AlignedScalarRows ScalarFrames

/-- Number cells along diagonals of constant region + index. For diagonal
d, the keys lie between d² and d² + d. The proof only needs equal cells
to give equal keys: a collision could reject a valid crossing. -/
def key (cell : Addr) : Nat :=
  let d := cell.region + cell.index
  d * d + cell.index

def effect (u : LinkedUnit) : Effect :=
  (Write.check? u).map fun x => ⟨[], [key x.cell]⟩

theorem separate {u v : LinkedUnit}
    (ind : Independent (effect u) (effect v)) :
    ∃ (x : Write u) (y : Write v), x.cell ≠ y.cell := by
  obtain ⟨a,b,hu,hv,_,safe⟩ := ind
  unfold effect at hu hv
  obtain ⟨x,_,rfl⟩ := Option.map_eq_some_iff.mp hu
  obtain ⟨y,_,rfl⟩ := Option.map_eq_some_iff.mp hv
  refine ⟨x,y,fun eq => ?_⟩
  exact (safe _ List.mem_cons_self).2 (by simp [eq])

theorem legal {xs : List Nat} {D : Nat → Prop}
    (uniq : xs.Nodup) (disjoint : ∀ i ∈ xs, ¬D i) :
    Legal (fun _ _ => False) D xs := by
  induction xs generalizing D with
  | nil => trivial
  | cons x xs ih =>
    obtain ⟨outside, rest⟩ := List.nodup_cons.mp uniq
    refine ⟨⟨disjoint x List.mem_cons_self, fun _ h => h.elim⟩, ih rest ?_⟩
    intro i hi mem
    exact mem.elim (disjoint i (List.mem_cons_of_mem _ hi)) (fun eq => outside (eq ▸ hi))

variable {p q : Program} {pair : CheckedProbePair p q}

def rank (pair : CheckedProbePair p q) (i : Nat) : Nat := (target pair).idxOf i + 1

def valid (pair : CheckedProbePair p q) : Bool :=
  validate (fun i => effect (row pair i)) (rank pair) (source pair) (target pair)

structure Witness (pair : CheckedProbePair p q) : Prop where
  aligned : Alignment pair
  ok : valid pair = true

/-- The only permitted exchanges are independent literal writes, which
commute at every state. All other rows are barriers in the validator.
There are no additional edges or state guards to track. -/
def Witness.plan (h : Witness pair) : ProjectedSchedule.Plan where
  source := source pair
  target := target pair
  effect := fun i => effect (row pair i)
  rank := rank pair
  edge := fun _ _ => False
  accepted := h.ok
  legal := legal h.aligned.sourceUnique (fun _ _ x => x)
  free := fun _ _ _ _ _ _ h => h

def Witness.cuts (h : Witness pair) {w : World} (s : State w)
    (run : List LinkedUnit → M w Unit)
    (swap : ∀ {u v} (x : Write u) (y : Write v), x.cell ≠ y.cell → ∀ t : State w,
      run [u,v] t = run [v,u] t) :
    ProjectedSchedule.Cuts h.plan (row pair) run s where
  I := fun _ _ => True
  initial := trivial
  step := fun _ _ _ _ _ _ _ _ => trivial
  pair := by
    intro i _ j _ _ ind E t _ _ _
    obtain ⟨x,y,ne⟩ := separate (u := row pair i) (v := row pair j) ind
    exact swap x y ne t

def Witness.exactLayout (h : Witness pair) (ps : List HostPromise) : FixedLayout.Exact ps p q :=
  AlignedScalarRows.exactLayout h.aligned fun w _ d n =>
    ProjectedSchedule.eval n (h.cuts (linkState w d pair.before.ready) (runUnits n)
      (fun x y ne => x.evaluator y ne n))

theorem Witness.checkpoint (h : Witness pair) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d n p = beforeJobs w d n q :=
  AlignedScalarRows.checkpoint h.aligned w d n
    (ProjectedSchedule.machine n (h.cuts (linkState w d pair.before.ready) (Machine.runUnits n)
      (fun x y ne => x.machine y ne n)))

def check (pair : CheckedProbePair p q) : Except String (PLift (Witness pair)) := do
  let ⟨a⟩ ← AlignedScalarRows.check pair
  if h : valid pair then return ⟨⟨a,h⟩⟩
  else throw "conflicting schedule"

end EsmSplit.Approaches.Operations.ScalarSchedule

end
