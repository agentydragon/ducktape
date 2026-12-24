module

public import EsmSplit.CoreJS.Modules.CheckedLink
public import EsmSplit.CoreJS.Observation.HostObservation
public import EsmSplit.CoreJS.Strength
public import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

/-!
# Equivalence on the suspending machine

The bound covers the linked statements and the FIFO drain in `runProgram`.
Only `allOutcomes` compares the results at each bound, including exhaustion
and broken world promises. The other strengths quantify over observations
at some sufficient bound on each side. They record the queue and the heap
it retains even when an abrupt exit prevents the drain from finishing.

These are independent machine obligations. A certificate for the recursive
evaluator does not by itself establish them.
-/

namespace CoreJS.Machine.Suspending

open CoreJS.LinkedBehavior
open CoreJS.LinkedBehavior.JobObservation (Exit Observes Retained Snapshot retainedView snapshot)

variable {w : World} {d : Display} {p q r : Program} {worlds : World → Prop}
  {s t : Strength} {exit : Exit} {obs : Snapshot w}

/-- The production runner reaches this abrupt observation at some bound. -/
def Reaches (w : World) (d : Display) (p : Program) (exit : Exit) (obs : Snapshot w) : Prop :=
  ∃ result, Ends w d p result ∧ Observes result exit obs

/-- Use an observation of an actual bounded run directly. An abrupt
observation already rules out fuel exhaustion. -/
theorem reaches_iff_run :
    Reaches w d p exit obs ↔ ∃ n, Observes (runProgram w d n p) exit obs := by
  constructor
  · rintro ⟨_, ⟨n, run, _⟩, seen⟩
    exact ⟨n, by rw [run]; exact seen⟩
  · rintro ⟨n, seen⟩
    refine ⟨_, ⟨n, rfl, ?_⟩, seen⟩
    intro fuel
    rw [fuel] at seen
    exact seen

theorem reaches_iff {result : Res w Unit} (done : Ends w d p result) :
    Reaches w d p exit obs ↔ Observes result exit obs := by
  constructor
  · rintro ⟨_, other, seen⟩
    rw [done.unique other]
    exact seen
  · exact fun seen => ⟨_, done, seen⟩

def SameNormal (worlds : World → Prop) (p q : Program) : Prop :=
  ∀ w, worlds w → ∀ d (final : State w),
    Ends w d p (.ok () final) ↔ Ends w d q (.ok () final)

def SameExit (worlds : World → Prop) (p q : Program) (exit : Exit) : Prop :=
  ∀ w, worlds w → ∀ d (obs : Snapshot w), Reaches w d p exit obs ↔ Reaches w d q exit obs

/-- Both weaker strengths compare the entire normal state and user throws.
Only `upToStop` also compares abrupt observations of model stops and
uncaught engine errors. Neither compares the diagnostic text of a stop. -/
def Equivalent : Strength → (World → Prop) → Program → Program → Prop
  | .allOutcomes, worlds, p, q => ∀ w, worlds w → ∀ d n, runProgram w d n p = runProgram w d n q
  | .upToStop, worlds, p, q => SameNormal worlds p q ∧ ∀ exit, SameExit worlds p q exit
  | .endings, worlds, p, q => SameNormal worlds p q ∧ ∀ v, SameExit worlds p q (.user v)

/-- Normal and user-throw observations at one machine budget. A normal
result carries the whole store; an abrupt observation includes the pending
jobs and their retained heap. No condition is imposed on model stops. -/
structure EndingsAt (a b : Res w Unit) : Prop where
  normal : ∀ t, a = .ok () t ↔ b = .ok () t
  user : ∀ v obs, Observes a (.user v) obs ↔ Observes b (.user v) obs

theorem EndingsAt.refl (a : Res w Unit) : EndingsAt a a :=
  ⟨fun _ => Iff.rfl, fun _ _ => Iff.rfl⟩

theorem EndingsAt.thrown {v : Val} {a b : State w} (same : snapshot a v = snapshot b v) :
    EndingsAt (.throw v a) (.throw v b) := by
  exact ⟨by simp, fun _ _ => by simp only [Observes, same]⟩

/-- A shared continuation (in particular the FIFO drain) sees the same
normal state. Abrupt results skip it on both sides. -/
theorem EndingsAt.bind {a b : Res w Unit} (h : EndingsAt a b) (next : Unit → M w Unit) :
    EndingsAt (a.bindM next) (b.bindM next) := by
  by_cases done : ∃ t, a = .ok () t
  · obtain ⟨t, left⟩ := done
    rw [left, (h.normal t).mp left]
    exact .refl _
  · have skip (r : Res w Unit) (no : ¬ ∃ t, r = .ok () t) : r.bindM next = r := by
      cases r <;> first | rfl | exact (no ⟨_, rfl⟩).elim
    rw [skip a done, skip b (fun ⟨t, hit⟩ => done ⟨t, (h.normal t).mpr hit⟩)]
    exact h

/-- Lift the two actual linked schedules at the caller's unchanged budget
and display. The same fuel also bounds the continuation's job drain. -/
theorem EndingsAt.of_units (l : CheckedLink p w d) (r : CheckedLink q w d) {n : Nat}
    (rows : EndingsAt (runUnits n (unitsOf l.linked) l.ready) (runUnits n (unitsOf r.linked) r.ready)) :
    EndingsAt (runProgram w d n p) (runProgram w d n q) := by
  simp only [runProgram, M.bind_apply, l.equation, r.equation]
  exact rows.bind _

theorem Equivalent.of_endingsAt
    (h : ∀ w, worlds w → ∀ d n, EndingsAt (runProgram w d n p) (runProgram w d n q)) :
    Equivalent .endings worlds p q := by
  constructor
  · intro w hw d t
    constructor
    · rintro ⟨n, hit, nf⟩
      exact ⟨n, ((h w hw d n).normal t).mp hit, nf⟩
    · rintro ⟨n, hit, nf⟩
      exact ⟨n, ((h w hw d n).normal t).mpr hit, nf⟩
  · intro v w hw d obs
    rw [reaches_iff_run, reaches_iff_run]
    exact exists_congr fun n => (h w hw d n).user v obs

/-- Two definite model stops rule out every normal result and every user
throw, even if their effects differ. Stop observations are separate. -/
theorem Equivalent.endings_of_unknown (both : ∀ w, worlds w → ∀ d,
    (∃ why t, Ends w d p (.unknown why t)) ∧ (∃ why t, Ends w d q (.unknown why t))) :
    Equivalent .endings worlds p q := by
  constructor
  · intro w hw d final
    obtain ⟨⟨_, _, l⟩, ⟨_, _, r⟩⟩ := both w hw d
    constructor
    · intro e; cases e.unique l
    · intro e; cases e.unique r
  · intro v w hw d obs
    obtain ⟨⟨_, _, l⟩, ⟨_, _, r⟩⟩ := both w hw d
    rw [reaches_iff l, reaches_iff r]
    simp [Observes]

theorem Equivalent.withStop (normalThrow : Equivalent .endings worlds p q)
    (stop : SameExit worlds p q .stop) : Equivalent .upToStop worlds p q :=
  ⟨normalThrow.1, fun | .user v => normalThrow.2 v | .stop => stop⟩

/-- Equality before draining suffices at the very same bound, even when
one of the queued jobs stops or schedules further work. -/
theorem run_eq_of_units (l : CheckedLink p w d) (r : CheckedLink q w d) {n : Nat}
    (same : runUnits n (unitsOf l.linked) l.ready = runUnits n (unitsOf r.linked) r.ready) :
    runProgram w d n p = runProgram w d n q := by
  simp only [runProgram, M.bind_apply, l.equation, r.equation, same]

theorem Equivalent.of_ends (same : ∀ w, worlds w → ∀ d result, Ends w d p result ↔ Ends w d q result) :
    Equivalent .upToStop worlds p q := by
  refine ⟨fun w hw d _ => same w hw d _, ?_⟩
  intro exit w hw d obs
  simp only [Reaches, same w hw d]

/-- An offset may change when a result appears, never which one.
Keep the exact result, including stop diagnostics and retained state. -/
theorem ends_of_offset {k : Nat}
    (same : ∀ w, worlds w → ∀ d n, runProgram w d (n + k) p = runProgram w d (n + k) q) :
    ∀ w, worlds w → ∀ d result, Ends w d p result ↔ Ends w d q result := by
  intro w hw d result
  constructor
  · rintro ⟨n, hit, nf⟩
    exact ⟨n + k, (same w hw d n).symm.trans (fuel_mono hit nf (Nat.le_add_right n k)), nf⟩
  · rintro ⟨n, hit, nf⟩
    exact ⟨n + k, (same w hw d n).trans (fuel_mono hit nf (Nat.le_add_right n k)), nf⟩

theorem Equivalent.of_offset {k : Nat}
    (same : ∀ w, worlds w → ∀ d n, runProgram w d (n + k) p = runProgram w d (n + k) q) :
    Equivalent .upToStop worlds p q :=
  of_ends (ends_of_offset same)

theorem Equivalent.of_runs (s : Strength)
    (same : ∀ w, worlds w → ∀ d n, runProgram w d n p = runProgram w d n q) :
    Equivalent s worlds p q := by
  have up := of_offset (k := 0) same
  cases s
  · exact same
  · exact up
  · exact ⟨up.1, fun v => up.2 (.user v)⟩

theorem Equivalent.weaken (h : Equivalent s worlds p q) (t : Strength) :
    Equivalent (s.meet t) worlds p q := by
  cases s with
  | allOutcomes => exact of_runs _ h
  | upToStop =>
    cases t
    · exact h
    · exact h
    · exact ⟨h.1, fun v => h.2 (.user v)⟩
  | endings => exact h

/-- Every level except `endings` rules out an observable difference. -/
theorem Equivalent.observable (h : Equivalent s worlds p q) (level : s ≠ .endings) :
    Equivalent .upToStop worlds p q := by
  cases s with
  | endings => exact (level rfl).elim
  | _ => exact h.weaken .upToStop

theorem Equivalent.endings (h : Equivalent s worlds p q) : Equivalent .endings worlds p q := by
  cases s <;> exact h.weaken .endings

theorem Equivalent.refl (s : Strength) (worlds : World → Prop) (p : Program) :
    Equivalent s worlds p p :=
  of_runs s fun _ _ _ _ => rfl

theorem Equivalent.symm (h : Equivalent s worlds p q) : Equivalent s worlds q p := by
  cases s
  · exact fun w hw d n => (h w hw d n).symm
  all_goals exact ⟨fun w hw d f => (h.1 w hw d f).symm, fun e w hw d o => (h.2 e w hw d o).symm⟩

theorem Equivalent.mono {ws : World → Prop} (h : Equivalent s worlds p q) (sub : ∀ w, ws w → worlds w) :
    Equivalent s ws p q := by
  cases s
  · exact fun w hw => h w (sub w hw)
  all_goals exact ⟨fun w hw => h.1 w (sub w hw), fun e w hw => h.2 e w (sub w hw)⟩

theorem Equivalent.trans_same (hpq : Equivalent s worlds p q) (hqr : Equivalent s worlds q r) :
    Equivalent s worlds p r := by
  cases s
  · exact fun w hw d n => (hpq w hw d n).trans (hqr w hw d n)
  all_goals
    exact ⟨fun w hw d f => (hpq.1 w hw d f).trans (hqr.1 w hw d f),
      fun e w hw d o => (hpq.2 e w hw d o).trans (hqr.2 e w hw d o)⟩

theorem Equivalent.trans (hpq : Equivalent s worlds p q) (hqr : Equivalent t worlds q r) :
    Equivalent (s.meet t) worlds p r := by
  apply trans_same (hpq.weaken t)
  rw [Strength.meet_comm]
  exact hqr.weaken s

/-- A single pair of completed runs suffices to refute exit equivalence
when their observations differ. More fuel cannot change either result. -/
theorem SameExit.snapshots (h : SameExit worlds p q exit) (hw : worlds w)
    {other : Snapshot w} (left : Reaches w d p exit obs) (right : Reaches w d q exit other) :
    obs = other := by
  obtain ⟨result, done, seen⟩ := right
  have transferred := (reaches_iff done).mp ((h w hw d obs).mp left)
  cases result <;> simp only [Observes] at seen transferred
  all_goals first | contradiction | exact transferred.2.symm.trans seen.2

/-- Equality includes every queued job in order, with its arguments. -/
theorem SameExit.jobs (h : SameExit worlds p q exit) (hw : worlds w)
    {a b : State w} {x y : Val}
    (left : Reaches w d p exit (snapshot a x)) (right : Reaches w d q exit (snapshot b y)) :
    a.jobs = b.jobs :=
  congrArg Snapshot.jobs (h.snapshots hw left right)

/-- A binding retained by a job survives at the same address with the
same contents. Matching only the FIFO of handler addresses would lose this. -/
theorem SameExit.retained_cell (h : SameExit worlds p q exit) (hw : worlds w)
    {a b : State w} {x y : Val} {cell binding}
    (left : Reaches w d p exit (snapshot a x)) (right : Reaches w d q exit (snapshot b y))
    (kept : Retained a (.cell cell)) (live : a.cellAt cell = some binding) :
    Retained b (.cell cell) ∧ b.cellAt cell = some binding := by
  have read := congrArg (fun o => o.retained (.cell cell)) (h.snapshots hw left right)
  simp only [snapshot, retainedView, ite_eq_left kept, content, live, Option.map_some] at read
  split at read
  · rename_i found
    exact ⟨found, by simpa using read.symm⟩
  · contradiction

end CoreJS.Machine.Suspending

end
