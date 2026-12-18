module

public import Operations.AlignedScalarRows
public import Operations.ProjectedSchedule
public import Operations.ScalarFrames
public import Operations.ScheduleIndex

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

def slots (pair : CheckedProbePair p q) :=
  ScheduleIndex.ofKeys (source pair) (target pair)

def unitAt (pair : CheckedProbePair p q) :=
  row pair ∘ ScheduleIndex.slot (slots pair).sourceKeys

def effects (pair : CheckedProbePair p q) := effect ∘ unitAt pair

structure Witness (pair : CheckedProbePair p q) : Prop where
  aligned : Alignment pair
  ok : (slots pair).validate (effects pair) = true

theorem Witness.project (h : Witness pair) :
    (slots pair).source.map (unitAt pair) = (source pair).map (row pair) ∧
    (slots pair).target.map (unitAt pair) = (target pair).map (row pair) := by
  have cover := (ScheduleIndex.checked h.ok).1
  constructor
  · rw [unitAt, ← List.map_map, cover.left]
    simp [slots, ScheduleIndex.ofKeys]
  · rw [unitAt, ← List.map_map, cover.right]
    simp [slots, ScheduleIndex.ofKeys]

/-- The only permitted exchanges are independent literal writes, which
commute at every state. All other rows are barriers in the validator.
There are no additional edges or state guards to track. -/
def Witness.plan (h : Witness pair) : ProjectedSchedule.Plan where
  source := (slots pair).source
  target := (slots pair).target
  effect := effects pair
  rank := (slots pair).rank
  edge := fun _ _ => False
  accepted := ScheduleIndex.accepted h.ok
  legal := legal List.nodup_range (fun _ _ x => x)
  free := fun _ _ _ _ _ _ h => h

def Witness.cuts (h : Witness pair) {w : World} (s : State w)
    (run : List LinkedUnit → M w Unit)
    (swap : ∀ {u v} (x : Write u) (y : Write v), x.cell ≠ y.cell → ∀ t : State w,
      run [u,v] t = run [v,u] t) :
    ProjectedSchedule.Cuts h.plan (unitAt pair) run s where
  I := fun _ _ => True
  initial := trivial
  step := fun _ _ _ _ _ _ _ _ => trivial
  pair := by
    intro i _ j _ _ ind E t _ _ _
    obtain ⟨x,y,ne⟩ := separate (u := unitAt pair i) (v := unitAt pair j) ind
    exact swap x y ne t

def Witness.exactLayout (h : Witness pair) (ps : List HostPromise) : FixedLayout.Exact ps p q :=
  AlignedScalarRows.exactLayout h.aligned fun w _ d n => by
    rw [← h.project.1, ← h.project.2]
    exact ProjectedSchedule.eval n (h.cuts (linkState w d pair.before.ready) (runUnits n)
      (fun x y ne => x.evaluator y ne n))

theorem Witness.checkpoint (h : Witness pair) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d n p = beforeJobs w d n q :=
  AlignedScalarRows.checkpoint h.aligned w d n (by
    rw [← h.project.1, ← h.project.2]
    exact ProjectedSchedule.machine n (h.cuts (linkState w d pair.before.ready) (Machine.runUnits n)
      (fun x y ne => x.machine y ne n)))

/-- Translate each dense slot to its occurrence ID before consulting the
same source lookup used by both alignment checks. -/
@[noinline] def scanPrepared (x : ScheduleIndex) (lookup : Nat → LinkedUnit) : Bool :=
  ScheduleFrontier.scan (fun i => effect (lookup (ScheduleIndex.slot x.sourceKeys i)))
    x.rank {} x.source

def check (pair : CheckedProbePair p q) : Except String (PLift (Witness pair)) := do
  let x := slots pair
  let prepared ← checkWith pair (C := x.check = true) fun _ => do
    let ⟨ok⟩ ← x.checkKeys
    have cov := ScheduleIndex.coverage ok
    return ⟨⟨ok, by simpa [x, slots, ScheduleIndex.ofKeys] using cov.distinct,
      by simpa [x, slots, ScheduleIndex.ofKeys] using cov.keyPerm⟩⟩
  if ok : scanPrepared x prepared.lookup then
    have scanned : scanPrepared x (row pair) = true := prepared.agrees ▸ ok
    return ⟨⟨prepared.aligned, ScheduleIndex.validated prepared.coverage scanned⟩⟩
  else throw "conflicting schedule"

end EsmSplit.Approaches.Operations.ScalarSchedule

end
