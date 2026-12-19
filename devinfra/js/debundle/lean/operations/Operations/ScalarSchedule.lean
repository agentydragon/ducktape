module

public import Operations.AlignedScalarRows
public import Operations.FixedLayoutContract
public import Operations.ProjectedSchedule
public import Operations.ScalarFramesAudit
public import Operations.ScalarKey
public import Operations.ScheduleIndex
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.OrderedRun

@[expose] public section

namespace EsmSplit.Approaches.Operations.AlignedScalarRows

open CoreJS CoreJS.LinkedBehavior

private theorem linked {p w d} (probe : CheckedLink p World.probe []) (actual : CheckedLink p w d) :
    actual.linked = probe.linked ∧ actual.ready = linkState w d probe.ready :=
  Res.ok.inj (actual.equation.symm.trans (link_from_probe probe w d))

/-- Supply the exchange on the one row function at the original bound. Transport
from each true link first, so row scopes need only agree on the relevant cells. -/
def exactLayout {ps p q} {pair : CheckedProbePair p q} (a : Alignment pair)
    (exchange : ∀ w, HostPromise.Worlds ps w → ∀ d n,
      let s := linkState w d pair.before.ready
      runUnits n ((source pair).map (row pair)) s = runUnits n ((target pair).map (row pair)) s) :
    FixedLayout.Exact ps p q where
  pair := pair
  exports := a.exports
  rows := by
    intro w hw d n l r
    obtain ⟨ls, lr⟩ := linked pair.before l
    obtain ⟨rs, rr⟩ := linked pair.after r
    rw [ls, rs, lr, rr, ← a.ready]
    exact (congrFun (runUnits_same n a.left.units) _).trans
      ((exchange w hw d n).trans (congrFun (runUnits_same n a.right.units) _).symm)

end EsmSplit.Approaches.Operations.AlignedScalarRows

namespace EsmSplit.Approaches.Operations.ScalarSchedule

open CoreJS CoreJS.LinkedBehavior SemanticCut ScheduleFrontier AlignedScalarRows ScalarFrames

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

/-- Full mode treats inert rows as barriers. Mixed mode applies the same
scan to the active IDs and checks the first tick before filtering. -/
inductive Mode where
  | full
  | mixed

def active (r : Nat → LinkedUnit) (xs : List Nat) := xs.filter fun i => !(r i).stmt.inert

private theorem filtered (r : Nat → LinkedUnit) (xs : List Nat) :
    (xs.map r).filter (fun u => !u.stmt.inert) = (active r xs).map r := by
  induction xs with
  | nil => rfl
  | cons i xs ih => by_cases idle : (r i).stmt.inert = true <;> simp_all [active]

def Mode.keys (mode : Mode) (lookup : Nat → LinkedUnit) (ids : List Nat) :=
  match mode with
  | .full => ids
  | .mixed => active lookup ids

def slots (pair : CheckedProbePair p q) (mode : Mode := .full) :=
  ScheduleIndex.ofKeys (mode.keys (row pair) (source pair)) (mode.keys (row pair) (target pair))

def Mode.unitAt (mode : Mode) (pair : CheckedProbePair p q) :=
  row pair ∘ ScheduleIndex.slot (slots pair mode).sourceKeys

/-- Full-schedule callers address slots without choosing a projection. -/
abbrev unitAt (pair : CheckedProbePair p q) := Mode.full.unitAt pair

structure Witness (pair : CheckedProbePair p q) (mode : Mode := .full) : Prop where
  aligned : Alignment pair
  start : mode = .mixed →
    OrderedMachine.sameStart ((source pair).map (row pair)) ((target pair).map (row pair)) = true
  ok : (slots pair mode).validate (effect ∘ mode.unitAt pair) = true

variable {mode : Mode}

theorem projectSlots {f : Nat → Effect} (ok : (slots pair mode).validate f = true) :
    (slots pair mode).source.map (mode.unitAt pair) = (mode.keys (row pair) (source pair)).map (row pair) ∧
    (slots pair mode).target.map (mode.unitAt pair) = (mode.keys (row pair) (target pair)).map (row pair) := by
  have cover := (ScheduleIndex.checked ok).1
  constructor
  · rw [Mode.unitAt, ← List.map_map, cover.left]
    simp [slots, ScheduleIndex.ofKeys]
  · rw [Mode.unitAt, ← List.map_map, cover.right]
    simp [slots, ScheduleIndex.ofKeys]

/-- The only permitted exchanges are independent literal writes, which
commute at every state. All other rows are barriers in the validator.
There are no additional edges or state guards to track. -/
def Witness.plan (h : Witness pair mode) : ProjectedSchedule.Plan where
  source := (slots pair mode).source
  target := (slots pair mode).target
  effect := effect ∘ mode.unitAt pair
  rank := (slots pair mode).rank
  edge := fun _ _ => False
  accepted := ScheduleIndex.accepted h.ok
  legal := legal List.nodup_range (fun _ _ x => x)
  free := fun _ _ _ _ _ _ h => h

def Witness.cuts (h : Witness pair mode) {w : World} (s : State w)
    (run : List LinkedUnit → M w Unit)
    (swap : ∀ {u v} (x : Write u) (y : Write v), x.cell ≠ y.cell → ∀ t : State w,
      run [u,v] t = run [v,u] t) :
    ProjectedSchedule.Cuts h.plan (mode.unitAt pair) run s where
  I := fun _ _ => True
  initial := trivial
  step := fun _ _ _ _ _ _ _ _ => trivial
  pair := by
    intro i _ j _ _ ind E t _ _ _
    obtain ⟨x,y,ne⟩ := separate (u := mode.unitAt pair i) (v := mode.unitAt pair j) ind
    exact swap x y ne t

private theorem liftRuns {a b : List LinkedUnit} (perm : a.Perm b)
    (start : OrderedMachine.sameStart a b = true) (s : State w) (root : s.region = 0)
    (eval : ∀ n, runUnits n (a.filter (fun u => !u.stmt.inert)) s =
      runUnits n (b.filter (fun u => !u.stmt.inert)) s)
    (machine : ∀ n, Machine.runUnits n (a.filter (fun u => !u.stmt.inert)) s =
      Machine.runUnits n (b.filter (fun u => !u.stmt.inert)) s) (n : Nat) :
    runUnits n a s = runUnits n b s ∧ Machine.runUnits n a s = Machine.runUnits n b s := by
  have len := perm.length_eq
  constructor
  · cases n with
    | zero => cases a <;> cases b <;> first | rfl | simp at len
    | succ k => rw [HoistedFunctionLink.runUnits_filter_inert k a s root,
        HoistedFunctionLink.runUnits_filter_inert k b s root, eval]
  · apply OrderedMachine.runUnits_from_two _ _ n (fun _ => start)
    · cases a <;> cases b <;> simp_all
    · intro k
      rw [OrderedMachine.filter_inert k a s root, OrderedMachine.filter_inert k b s root, machine]

/-- The scalar and guarded layout adapters still require a recursive
audit. Keep it out of the shared schedule and interval proofs. -/
theorem auditCuts {a : ProjectedSchedule.Plan} {row : Nat → LinkedUnit} {s : State w}
    (fuel : Nat) (cuts : ProjectedSchedule.Cuts a row (runUnits fuel) s) :
    runUnits fuel (a.source.map row) s = runUnits fuel (a.target.map row) s :=
  ProjectedSchedule.common cuts rfl (OrderedRows.append _ (execStmt fuel) (fun _ _ => rfl) rfl)

private theorem scannedRuns (h : Witness pair mode) (s : State w) (n : Nat) :
    let a := (mode.keys (row pair) (source pair)).map (row pair)
    let b := (mode.keys (row pair) (target pair)).map (row pair)
    runUnits n a s = runUnits n b s ∧ Machine.runUnits n a s = Machine.runUnits n b s := by
  dsimp only
  have projection := projectSlots h.ok
  rw [← projection.1, ← projection.2]
  exact ⟨auditCuts n (h.cuts s (runUnits n) (fun x y ne => x.evaluator y ne n)),
    ProjectedSchedule.machine n (h.cuts s (Machine.runUnits n) (fun x y ne => x.machine y ne n))⟩

theorem Witness.runs (h : Witness pair mode) (w : World) (d : Display) (n : Nat) :
    let a := (source pair).map (row pair)
    let b := (target pair).map (row pair)
    let s := linkState w d pair.before.ready
    runUnits n a s = runUnits n b s ∧ Machine.runUnits n a s = Machine.runUnits n b s := by
  let s := linkState w d pair.before.ready
  cases mode with
  | full => exact scannedRuns h s n
  | mixed =>
    apply liftRuns (h.aligned.order.map (row pair)) (h.start rfl) s pair.before.ready_root _ _ n
    · intro k
      rw [filtered, filtered]
      exact (scannedRuns h s k).1
    · intro k
      rw [filtered, filtered]
      exact (scannedRuns h s k).2

def Witness.exactLayout (h : Witness pair mode) (ps : List HostPromise) : FixedLayout.Exact ps p q :=
  AlignedScalarRows.exactLayout h.aligned fun w _ d n => (h.runs w d n).1

theorem Witness.checkpoint (h : Witness pair mode) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d n p = beforeJobs w d n q :=
  AlignedScalarRows.checkpoint h.aligned w d n (h.runs w d n).2

/-- Translate each dense slot to its occurrence ID before consulting the
same source lookup used by both alignment checks. -/
@[noinline] def scanPrepared (x : ScheduleIndex) (lookup : Nat → LinkedUnit) : Bool :=
  ScheduleFrontier.scan (fun i => effect (lookup (ScheduleIndex.slot x.sourceKeys i)))
    x.rank {} x.source

/-- Share the full index exactly when neither list of keys changed. -/
def selectIndex (src dst : List Nat) (full : ScheduleIndex)
    (eq : full = ScheduleIndex.ofKeys src dst) (keys : full.check = true)
    (a b : List Nat) :
    Except String {x : ScheduleIndex // x = ScheduleIndex.ofKeys a b ∧ x.check = true} := do
  if same : a = src ∧ b = dst then
    return ⟨full, by rw [same.1, same.2]; exact ⟨eq, keys⟩⟩
  let x := ScheduleIndex.ofKeys a b
  let ⟨ok⟩ ← x.checkKeys
  return ⟨x, rfl, ok⟩

/-- Preserve the full occurrence index and lookup across alignment,
effect synthesis and validation. No motion decision has yet been made. -/
structure PreparedSlots (pair : CheckedProbePair p q) where
  index : ScheduleIndex
  exactIndex : index = slots pair
  rows : Prepared pair (index.check = true)

def prepare (pair : CheckedProbePair p q) : Except String (PreparedSlots pair) := do
  let src := source pair
  let dst := target pair
  let full := ScheduleIndex.ofKeys src dst
  let prepared ← checkWith pair (C := full.check = true) fun _ => do
    let ⟨ok⟩ ← full.checkKeys
    have cov := ScheduleIndex.coverage ok
    return ⟨⟨ok, by simpa [full, src, ScheduleIndex.ofKeys] using cov.distinct,
      by simpa [full, src, dst, ScheduleIndex.ofKeys] using cov.keyPerm⟩⟩
  return ⟨full, rfl, prepared⟩

def checkPreparedDetailed (pre : PreparedSlots pair) (mode : Mode) :
    Except ScheduleIndex.Failure (PLift (Witness pair mode)) := do
  let src := source pair
  let dst := target pair
  let ⟨full, exactIndex, prepared⟩ := pre
  let ⟨start⟩ ← (show Except String (PLift (mode = .mixed →
      OrderedMachine.sameStart (src.map (prepared.lookup)) (dst.map (prepared.lookup)) = true)) from do
    match tag : mode with
    | .full => return ⟨by simp [tag]⟩
    | .mixed =>
      if ok : OrderedMachine.sameStart (src.map (prepared.lookup)) (dst.map (prepared.lookup)) then
        return ⟨fun _ => ok⟩
      throw "different first machine transition").mapError .other
  let ⟨x, eq, checked⟩ ← (selectIndex src dst full exactIndex prepared.coverage
    (mode.keys prepared.lookup src) (mode.keys prepared.lookup dst)).mapError .other
  let fx := fun i => effect (prepared.lookup (ScheduleIndex.slot x.sourceKeys i))
  let ⟨ok⟩ ← x.scanChecked checked fx
    (match mode with | .full => "conflicting schedule" | .mixed => "active order conflict")
  return ⟨by
    change scanPrepared x prepared.lookup = true at ok
    rw [prepared.agrees] at eq start ok
    rw [eq] at checked ok
    exact ⟨prepared.aligned, start, ScheduleIndex.validated checked ok⟩⟩

theorem checkPreparedDetailed_sound {pre : PreparedSlots pair} {mode msg b}
    (h : checkPreparedDetailed pre mode = .error (.conflict msg b)) :
    b.Valid (slots pair mode) (effect ∘ mode.unitAt pair) := by
  obtain ⟨full, exactIndex, prepared⟩ := pre
  unfold checkPreparedDetailed at h
  obtain ⟨⟨start⟩, _, h⟩ := ScheduleIndex.Failure.afterOther h
  obtain ⟨⟨x, eq, checked⟩, _, h⟩ := ScheduleIndex.Failure.afterOther h
  rcases ScheduleIndex.Failure.atBind h with err | ⟨_, _, falseHit⟩
  · have valid := ScheduleIndex.scanChecked_sound err
    rw [prepared.agrees] at eq valid
    rw [eq] at valid
    exact valid
  · cases falseHit

def checkPrepared (pre : PreparedSlots pair) (mode : Mode) : Except String (PLift (Witness pair mode)) :=
  (checkPreparedDetailed pre mode).mapError ScheduleIndex.Failure.erase

def check (pair : CheckedProbePair p q) (mode : Mode := .full) :
    Except String (PLift (Witness pair mode)) := do
  checkPrepared (← prepare pair) mode

end EsmSplit.Approaches.Operations.ScalarSchedule

end
