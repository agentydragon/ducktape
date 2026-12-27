module

public import CoreJS.Machine.Job
import CoreJS.Preserve.Machine

@[expose] public section

/-! # A larger step bound changes nothing but running out of steps -/

namespace CoreJS

variable {W : World}

/-- `r'` is `r`, unless `r` is out of fuel. -/
def Res.le {α : Type} (r r' : Res W α) : Prop :=
  r = .fuel ∨ r = r'

/-- `m'` does what `m` does, in every state where `m` finishes. -/
def M.le {α : Type} (m m' : M W α) : Prop :=
  ∀ s, (m s).le (m' s)

@[inherit_doc] scoped infix:50 " ⊑ " => M.le

theorem M.le_refl {α : Type} (m : M W α) : m ⊑ m := fun _ => .inr rfl

theorem M.le_bind {α β : Type} {m m' : M W α} {f f' : α → M W β} (h : m ⊑ m') (next : ∀ a, f a ⊑ f' a) :
    m >>= f ⊑ m' >>= f' := by
  intro s
  simp only [M.bind_apply]
  rcases h s with e | e
  · exact .inl (by rw [e])
  · rw [← e]
    cases m s with
    | ok a t => exact next a t
    | _ => exact .inr rfl

end CoreJS

namespace CoreJS.Machine.Suspending

variable {W : World} {n m : Nat}

/-- A machine that meets a larger bound does the same, unless it ran out of steps. -/
private theorem _root_.CoreJS.Keeps.le {α : Type} [HasVisible α] {m m' : M W α} (h : Keeps (fun _ => True) m m') : m ⊑ m' :=
  fun s => (h s (Inv.all s)).1.imp_right Eq.symm

/-- A linked row enters its own region and resets it after execution. Both
operations preserve the machine's fuel ordering. -/
theorem unitStep_le (le : n ≤ m) (id : Nat) (env : Env) (stmt : Stmt) :
    (inRegion id (execStmt n env stmt) : M W Flow) ⊑ inRegion id (execStmt m env stmt) := by
  intro s
  rw [inRegion_result, inRegion_result]
  rcases (execStmt.keeps (s := stmt) trivial le (.all env)).le { s with region := id + 1 } with h | h
  · exact .inl (by rw [h])
  · exact .inr (by rw [h])

/-- Once the row exhausts a known budget, every smaller budget exhausts too. -/
theorem unitStep_fuel_of_le {id : Nat} {env : Env} {stmt : Stmt} {s : State W}
    (le : n ≤ m) (short : inRegion id (execStmt m env stmt) s = .fuel) :
    inRegion id (execStmt n env stmt) s = .fuel :=
  (unitStep_le le id env stmt s).elim (fun h => h) (·.trans short)

theorem runUnits_le (le : n ≤ m) (units : List LinkedUnit) :
    (runUnits n units : M W Unit) ⊑ runUnits m units := by
  induction units with
  | nil => exact M.le_refl _
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    exact M.le_bind (unitStep_le le id env stmt) fun _ => ih

private theorem executeJob.keeps (le : n ≤ m) (job : Job) :
    Keeps (W := W) (fun _ => True) (executeJob n job) (executeJob m job) := by
  have call := call.keeps (W := W) (V := fun _ => True) trivial le
  unfold executeJob
  keeps

private theorem stepJob_le (le : n ≤ m) :
    (stepJob n : M W (Option (Job × ReactionResult W))) ⊑ stepJob m := by
  intro s
  unfold stepJob
  split
  · exact .inr rfl
  · exact ((executeJob.keeps le _).map fun _ _ => .all _).le _

/-- The job count and the step limit per activation can grow independently.
New jobs scheduled by a resumption are included in the recursive drain. -/
theorem drainJobs_le (le : n ≤ m) {i j : Nat} (budget : i ≤ j) :
    (drainJobs n i : M W Unit) ⊑ drainJobs m j := by
  induction i generalizing j with
  | zero =>
    intro s
    by_cases empty : s.jobs = .empty
    · rw [drainJobs_of_empty empty, drainJobs_of_empty empty]
      exact .inr rfl
    · exact .inl (by simp [drainJobs, JobQueue.isEmpty_iff, empty])
  | succ i ih =>
    cases j with
    | zero => omega
    | succ j =>
      rw [drainJobs, drainJobs]
      refine M.le_bind (stepJob_le le) ?_
      rintro (_ | _)
      · exact M.le_refl _
      · exact ih (Nat.le_of_succ_le_succ budget)

/-- A successful checkpoint has neither pending jobs nor unhandled host
callback errors. This says nothing about promises with no runnable reaction. -/
theorem drainJobs_clean {budget : Nat} {s t : State W}
    (done : drainJobs n budget s = .ok () t) : t.jobs = .empty ∧ t.microtaskErrors = #[] := by
  have finish {a : State W} (empty : a.jobs = .empty) (ok : finishCheckpoint a = .ok () t) :
      t.jobs = .empty ∧ t.microtaskErrors = #[] := by
    obtain ⟨clean, rfl⟩ := finishCheckpoint_ok_iff.mp ok
    exact ⟨empty, clean⟩
  induction budget generalizing s with
  | zero =>
    simp only [drainJobs] at done
    split at done
    · rename_i empty
      exact finish (JobQueue.isEmpty_iff.mp empty) done
    · contradiction
  | succ budget ih =>
    rw [drainJobs, M.bind_apply] at done
    cases step : stepJob n s with
    | ok result mid =>
      rw [step] at done
      cases result with
      | some => exact ih done
      | none =>
        obtain ⟨empty, rfl⟩ := stepJob_none_iff.mp step
        exact finish empty done
    | _ => simp [step] at done

/-- Finishing the drain consumes even jobs enqueued by earlier jobs. -/
theorem drainJobs_empty {budget : Nat} {s t : State W}
    (done : drainJobs n budget s = .ok () t) : t.jobs = .empty :=
  (drainJobs_clean done).1

/-- A normal result reported by the production machine has no queued jobs. -/
theorem normal_empty {p : Program} {d : Display} {t : State W}
    (done : runProgram W d n p = .ok () t) : t.jobs = .empty := by
  simp only [runProgram, M.bind_apply] at done
  split at done
  · split at done
    · exact drainJobs_empty done
    all_goals contradiction
  all_goals contradiction

theorem fuel_mono {p : Program} {d : Display} {r : Res W Unit}
    (done : runProgram W d n p = r) (nf : r ≠ .fuel) (le : n ≤ m) :
    runProgram W d m p = r := by
  have more : (runProgram W d n p).le (runProgram W d m p) :=
    M.le_bind (M.le_refl (link p)) (fun linked =>
      M.le_bind (runUnits_le le (unitsOf linked)) (fun _ => drainJobs_le le le)) (initialState W p.regions d)
  exact (more.resolve_left (fun e => nf (done.symm.trans e))).symm.trans done

/-- The list ends with `r` once the bound is large enough. -/
def UnitsEnd (us : List LinkedUnit) (s : State W) (r : Res W Unit) : Prop :=
  ∃ n, runUnits n us s = r ∧ r ≠ .fuel

theorem UnitsEnd.at_least {us : List LinkedUnit} {s : State W} {r : Res W Unit} (h : UnitsEnd us s r) :
    ∃ N, ∀ n, N ≤ n → runUnits n us s = r := by
  obtain ⟨N, ran, nf⟩ := h
  exact ⟨N, fun n le => ((runUnits_le le us s).resolve_left fun e => nf (ran.symm.trans e)).symm.trans ran⟩

theorem UnitsEnd.unique {us : List LinkedUnit} {s : State W} {r r' : Res W Unit}
    (a : UnitsEnd us s r) (b : UnitsEnd us s r') : r = r' := by
  obtain ⟨N, ha⟩ := a.at_least
  obtain ⟨M, hb⟩ := b.at_least
  rw [← ha _ (Nat.le_max_left N M), ← hb _ (Nat.le_max_right N M)]

/-- Both lists end in the same way, and one runs forever only if the other does. -/
def SameEnd (us vs : List LinkedUnit) (s : State W) : Prop := ∀ r, UnitsEnd us s r ↔ UnitsEnd vs s r

theorem SameEnd.of_end {us vs : List LinkedUnit} {s : State W} {r : Res W Unit}
    (a : UnitsEnd us s r) (b : UnitsEnd vs s r) : SameEnd us vs s :=
  fun _ => ⟨fun h => h.unique a ▸ b, fun h => h.unique b ▸ a⟩

theorem SameEnd.of_eventually {us vs : List LinkedUnit} {s : State W} (N : Nat)
    (h : ∀ n, N ≤ n → runUnits n us s = runUnits n vs s) : SameEnd us vs s := by
  have one {us vs : List LinkedUnit} (h : ∀ n, N ≤ n → runUnits n us s = runUnits n vs s) {r} :
      UnitsEnd us s r → UnitsEnd vs s r := fun a => by
    obtain ⟨M, ha⟩ := a.at_least
    obtain ⟨_, _, nf⟩ := a
    exact ⟨max N M, (h _ (Nat.le_max_left ..)).symm.trans (ha _ (Nat.le_max_right ..)), nf⟩
  exact fun _ => ⟨one h, one fun n le => (h n le).symm⟩

/-- An ending of the production runner includes the result of its job drain. -/
def Ends (w : World) (d : Display) (p : Program) (r : Res w Unit) : Prop :=
  ∃ n, runProgram w d n p = r ∧ r ≠ .fuel

theorem Ends.unique {p : Program} {d : Display} {r r' : Res W Unit}
    (a : Ends W d p r) (b : Ends W d p r') : r = r' := by
  obtain ⟨n, h, nf⟩ := a
  obtain ⟨m, h', nf'⟩ := b
  rw [← fuel_mono h nf (Nat.le_max_left n m), ← fuel_mono h' nf' (Nat.le_max_right n m)]

end CoreJS.Machine.Suspending

end
