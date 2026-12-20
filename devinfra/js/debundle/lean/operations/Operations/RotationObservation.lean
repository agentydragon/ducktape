module

public import Operations.HostRotation
public import Operations.MachineSchedule
public import EsmSplit.CoreJS.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

/-- Compare every visible exit, retaining the complete state when a
continuation can run. This makes no demand on exhausted budgets. -/
structure SameAt (a b : Res w Unit) : Prop where
  normal : ∀ t, a = .ok () t ↔ b = .ok () t
  visible : ∀ exit obs, Observes a exit obs ↔ Observes b exit obs

theorem SameAt.refl (a : Res w Unit) : SameAt a a :=
  ⟨fun _ => Iff.rfl,fun _ _ => Iff.rfl⟩

theorem SameAt.bind (h : SameAt a b) (k : Unit → M w Unit) : SameAt (a.bindM k) (b.bindM k) := by
  cases a with
  | ok _ t =>
    rw [(h.normal t).mp rfl]
    exact .refl _
  | _ =>
    cases b with
    | ok _ t => cases (h.normal t).mpr rfl
    | _ => exact h

/-- Every actual ending occurs again above the cut. Only there do we
compare the two executions, including any effects of the FIFO drain. -/
theorem equivalentAt {k : Nat} {worlds : World → Prop}
    (same : ∀ w, worlds w → ∀ d n, k ≤ n →
      SameAt (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q)) :
    Equivalent .upToStop worlds p q := by
  have runs (w) (hw : worlds w) (d n) (high : k ≤ n) :
      SameAt (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
    rw [MachineCheckpoint.finish, MachineCheckpoint.finish]
    exact (same w hw d n high).bind _
  constructor
  · intro w hw d final
    constructor
    · rintro ⟨n,hit,nf⟩
      exact ⟨n+k+2, ((runs w hw d (n+k) (by omega)).normal final).mp
        (fuel_mono hit nf (by omega)), nf⟩
    · rintro ⟨n,hit,nf⟩
      exact ⟨n+k+2, ((runs w hw d (n+k) (by omega)).normal final).mpr
        (fuel_mono hit nf (by omega)), nf⟩
  · intro exit w hw d obs
    constructor
    · rintro ⟨r,⟨n,hit,nf⟩,seen⟩
      refine reaches_iff_run.mpr ⟨n+k+2, ((runs w hw d (n+k) (by omega)).visible exit obs).mp ?_⟩
      rw [fuel_mono hit nf (show n ≤ n+k+2 by omega)]
      exact seen
    · rintro ⟨r,⟨n,hit,nf⟩,seen⟩
      refine reaches_iff_run.mpr ⟨n+k+2, ((runs w hw d (n+k) (by omega)).visible exit obs).mpr ?_⟩
      rw [fuel_mono hit nf (show n ≤ n+k+2 by omega)]
      exact seen

/-- One private declaration can cross a lookup that might stop. Only
the returning branch continues with a common post-state. -/
theorem Crossing.rows {s call first} (h : Crossing s call first) (w : World) (d : Display)
    (n : Nat) (enough : h.supplier.ticks ≤ n+2) :
    SameAt (Machine.runUnits (n+2) [call,first] (linkState w d s))
      (Machine.runUnits (n+2) [first,call] (linkState w d s)) := by
  have init := h.supplier.run w d _ enough
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨moved,same⟩ := h.stopped enough stop
    rw [cons, M.bind_abrupt stop, cons, M.bind_apply, init]
    change SameAt _ (Machine.runUnits (n+2) [call] (linkState w d h.supplier.mid))
    rw [cons, M.bind_abrupt moved]
    have gone : ∀ {r : Res w Flow}, r.Abrupt → ∀ t, Res.abruptAs r ≠ .ok () t := by
      intro r failed t
      cases r <;> first | contradiction | exact fun eq => by cases eq
    exact ⟨fun t => iff_of_false (gone stop t) (gone moved t), same⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow out =>
      obtain ⟨mid,firstRun,moved⟩ := h.supply enough ran
      simp only [cons, M.bind_apply, ran, firstRun, init, moved]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

theorem Checked.rows {s call first read} (h : Checked ps s call first read) (w : World) (hw : HostPromise.Worlds ps w) (d : Display)
    (n : Nat) (enough : max h.supplier.ticks h.dependent.ticks ≤ n+2) :
    SameAt (Machine.runUnits (n+2) [call,first,read] (linkState w d s))
      (Machine.runUnits (n+2) [first,read,call] (linkState w d s)) := by
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨left,right,visible⟩ := h.abrupt hw enough stop []
    exact ⟨fun t => iff_of_false (fun eq => by rw [eq] at left; exact left)
      (fun eq => by rw [eq] at right; exact right),visible⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow t =>
      rw [h.returned hw enough ran []]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

theorem SameAt.trans {c : Res w Unit} (ab : SameAt a b) (bc : SameAt b c) : SameAt a c :=
  ⟨fun t => (ab.normal t).trans (bc.normal t),
   fun exit obs => (ab.visible exit obs).trans (bc.visible exit obs)⟩

open RecordRotation

/-- Move the current declaration ahead of the peer, leaving the reached
state for the remaining crossings. -/
theorem writeRows {s call row} (h : DependentWrite ps s call row)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat)
    (enough : h.ticks ≤ n+2) (tail : List LinkedUnit) :
    SameAt (Machine.runUnits (n+2) (call :: row :: tail) (linkState w d s))
      (Machine.runUnits (n+2) (call :: tail)
        (linkState w d {s.assign h.dest h.value with region := 0})) := by
  by_cases stop : (step (n+2) call (linkState w d s)).Abrupt
  · obtain ⟨heap,cells,eq⟩ := assigned (linkState w d s) h.dest h.value
    obtain ⟨moved,one⟩ := acrossPut h.nz
      (accessOk_outsideRegion (s := linkState w d s) h.closed)
      h.safe heap cells (initial _ _ _ _) stop
    rw [← eq] at moved one
    let mid := linkState w d {s.assign h.dest h.value with region := 0}
    have late : (step (n+2) call mid).Abrupt := moved
    rw [cons, M.bind_abrupt stop, cons, M.bind_abrupt late]
    have gone : ∀ {r : Res w Flow}, r.Abrupt → ∀ t, Res.abruptAs r ≠ .ok () t := by
      intro r failed t
      cases r <;> first | contradiction | exact fun eq => by cases eq
    exact ⟨fun t => iff_of_false (gone stop t) (gone late t), one⟩
  · cases ran : step (n+2) call (linkState w d s) with
    | ok flow out =>
      obtain ⟨mid,early,replay,late⟩ := h.transfer w hw d n flow out enough ran
      have write := h.step w hw d n enough
      have eq := (Res.ok.inj (early.symm.trans write)).2
      subst mid
      change step (n+2) call (linkState w d {s.assign h.dest h.value with region := 0}) = _ at replay
      change step (n+2) row out = _ at late
      simp only [cons, M.bind_apply, ran, replay, late]
      exact .refl _
    | _ => rw [ran] at stop; exact (stop trivial).elim

/-- Build a chain at the original linked state. Every step checks its
inputs in the state actually reached by the preceding declarations. -/
def series? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe) :
    (rows : List LinkedUnit) → Option ((ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w →
      ∀ d n, ticks ≤ n+2 → SameAt (Machine.runUnits (n+2) (call :: rows) (linkState w d s))
        (Machine.runUnits (n+2) (rows ++ [call]) (linkState w d s))))
  | [] => some ⟨0,⟨fun _ _ _ _ _ => .refl _⟩⟩
  | row :: tail => do
    if row.stmt matches .decl .var _ (.obj _) | .decl .var _ (.func _) | .decl .var _ (.num _) then
      let h ← crossing? s call row
      let ⟨cost,⟨rest⟩⟩ ← series? ps call h.supplier.mid tail
      return ⟨max h.supplier.ticks cost,⟨by
        intro w hw d n enough
        have one : SameAt (Machine.runUnits (n+2) ([call,row] ++ tail) (linkState w d s))
            (Machine.runUnits (n+2) ([row,call] ++ tail) (linkState w d s)) := by
          rw [MachineExchange.append, MachineExchange.append]
          exact (h.rows w d n (by omega)).bind _
        simp only [List.cons_append, List.nil_append] at one
        apply one.trans
        have run := h.supplier.run w d (n+2) (by omega)
        simp only [List.cons_append, cons _ row, M.bind_apply, run]
        exact rest w hw d n (by omega)⟩⟩
    let h ← dependentWrite? ps s none call row
    let ⟨cost,⟨rest⟩⟩ ← series? ps call {s.assign h.dest h.value with region := 0} tail
    return ⟨max h.ticks cost,⟨by
      intro w hw d n enough
      apply (writeRows h w hw d n (by omega) tail).trans
      have run := h.step w hw d n (by omega)
      change step (n+2) row _ = _ at run
      rw [List.cons_append, cons _ row, M.bind_apply, run]
      exact rest w hw d n (by omega)⟩⟩

theorem scheduleSame {pair : CheckedProbePair p q} {count n : Nat}
    (sched : Schedule pair count) (w : World) (d : Display)
    (runs : SameAt
      (Machine.runUnits (n+2) ((active pair.before).take count) (linkState w d pair.before.ready))
      (Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready))) :
    SameAt (beforeJobs w d (n+2) p) (beforeJobs w d (n+2) q) := by
  have initial : (linkState w d pair.before.ready).region = 0 := sched.root
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
    ← sched.ready]
  rw [filter_inert n (unitsOf pair.before.linked) _ initial,
    filter_inert n (unitsOf pair.after.linked) _ initial]
  let us := active pair.before
  let vs := active pair.after
  change SameAt (Machine.runUnits (n+2) us _) (Machine.runUnits (n+2) vs _)
  rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
    MachineExchange.append, MachineExchange.append, sched.tail.runs w n]
  exact runs.bind _

/-- Compare the target's actual linked scopes with the proposed rotation.
A matching list of row IDs alone is insufficient. -/
def observation? (work : Prepared p q) (ps : List HostPromise) :
    Option (PLift (Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  match left : work.left with
  | [peer,first] =>
    let h ← crossing? work.pair.before.ready peer first
    let ⟨right⟩ ← (MachineExchange.checkOrdered [first,peer] work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := h.supplier.ticks)
      intro w _ d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact h.rows w d n (by omega)⟩
  | [call,first,read] =>
    guard (call.stmt matches .expr (.call ..))
    let h ← check? ps work.pair.before.ready call first read
    let ⟨right⟩ ← (MachineExchange.checkOrdered [first,read,call] work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := max h.supplier.ticks h.dependent.ticks)
      intro w hw d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact h.rows w hw d n (by omega)⟩
  | call :: rows =>
    guard (call.stmt matches .expr (.call ..))
    let ⟨cost,⟨runs⟩⟩ ← series? ps call work.pair.before.ready rows
    let ⟨right⟩ ← (MachineExchange.checkOrdered (rows ++ [call]) work.right).toOption
    let ⟨sched⟩ ← work.suffix.get.toOption
    return ⟨by
      apply equivalentAt (k := cost)
      intro w hw d n enough
      apply scheduleSame sched
      rw [← work.left_active, ← work.right_active, left, ← right.runs w n]
      exact runs w hw d n (by omega)⟩
  | [] => none

end EsmSplit.Approaches.Operations.HostRotation

end
