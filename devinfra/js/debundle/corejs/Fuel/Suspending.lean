module

public import CoreJS.Fuel.Machine
public import CoreJS.Machine.Job

@[expose] public section

namespace CoreJS.Machine.Suspending

variable {W : World} {n m : Nat}

/-- A pause installs the same pair of handlers with the same frames. Both
settlement and suspension depend only on the result of the activation. -/
private theorem activation_le (ih : Mono W n m) (promise : Addr) (c : Config) :
    (asyncActivation (call n) (run n) promise c : M W Val) ⊑ asyncActivation (call m) (run m) promise c := by
  unfold asyncActivation
  refine M.le_bind (attempt_le (ih.run c)) ?_
  have calls := Call.le.approx ih.call
  rintro (reason | result)
  · exact M.le_refl _
  · cases result <;> try exact M.le_refl _
    case flow =>
      exact M.le_bind (M.le_refl _) fun value =>
        (AsyncPrefix.complete_approx calls promise (.ok value)).le
    case paused value frames =>
      refine M.le_bind (attempt_le (awaitedPromise_approx calls value).le) ?_
      rintro (reason | awaited)
      · exact M.le_bind (M.le_refl _) fun _ => ih.call _ _ _
      · exact M.le_refl _

private theorem localCall_le (ih : Mono W n m) (f : Func) (closed : Env) (receiver : Val)
    (args : List Val) :
    (suspendingLocalCall (call n) (run n) f closed receiver args : M W Val) ⊑
      suspendingLocalCall (call m) (run m) f closed receiver args := by
  unfold suspendingLocalCall ordinaryCallBody
  repeat' first
    | exact activation_le ih _ _
    | exact (AsyncPrefix.complete_approx (Call.le.approx ih.call) _ _).le
    | machine_mono_part ih
    | mono_step

private theorem dispatch_le (ih : Mono W n m) (callee receiver : Val) (args : List Val) :
    (dispatch (call n) (run n) (converse n) callee receiver args : M W Val) ⊑
      dispatch (call m) (run m) (converse m) callee receiver args := by
  refine M.le_bind (M.le_refl (continuation? callee)) ?_
  rintro (_ | ⟨frames, promise, rejected⟩)
  · unfold dispatchCall dispatchCallWithDeferred hostInvoke
    dsimp only
    repeat' first | with_reducible exact localCall_le ih _ _ _ _ | machine_mono_part ih | mono_step
  · exact activation_le ih promise _

/-- Increasing the step bound preserves every non-fuel result, including
pauses and activation of a saved continuation by either reaction. -/
theorem mono : ∀ n m, n ≤ m → Mono W n m := by
  intro n
  induction n with
  | zero =>
    intro m _
    exact ⟨fun _ _ _ => M.le_outOfFuel _, fun _ _ _ => M.le_outOfFuel _,
      fun _ _ _ => M.le_outOfFuel _, fun _ => M.le_outOfFuel _⟩
  | succ n ih =>
    rintro (_ | m) h
    · omega
    have le := Nat.le_of_succ_le_succ h
    have sim := ih m le
    exact ⟨fun f receiver args => sim.call_of_dispatch f receiver args
      (fun g => dispatch_le sim g receiver args), sim.construct_succ, sim.converse_succ, sim.run_succ le⟩

/-- A linked row enters its own region and resets it after execution. Both
operations preserve the machine's fuel ordering. -/
theorem unitStep_le (le : n ≤ m) (id : Nat) (env : Env) (stmt : Stmt) :
    (inRegion id (execStmt n env stmt) : M W Flow) ⊑ inRegion id (execStmt m env stmt) := by
  unfold inRegion execStmt
  repeat' first | exact (mono n m le).run _ | mono_step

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

theorem executeJob_le (le : n ≤ m) (job : Job) :
    (executeJob n job : M W (ReactionResult W)) ⊑ executeJob m job := by
  have sim := mono (W := W) n m le
  cases job with
  | resolveThenable promise thenable then_ =>
    cases thenable <;> first
      | exact M.le_refl _
      | exact M.le_bind (sim.call _ _ _) fun _ => M.le_refl _
  | microtask callback =>
    unfold executeJob
    exact M.le_bind (attempt_le (sim.call _ _ _)) fun _ => M.le_refl _
  | reaction kind capability handler argument =>
    unfold executeJob
    refine M.le_bind (attempt_le ?_) ?_
    · cases handler <;> cases kind <;> first | exact sim.call _ _ _ | exact M.le_refl _
    · intro result
      refine M.le_bind (M.le_refl getState) fun _ => ?_
      cases capability <;> cases result <;> first
        | exact M.le_refl _
        | exact M.le_bind (M.le_map _ (sim.call _ _ _)) fun _ => M.le_refl _

theorem runJob_le (le : n ≤ m) (job : Job) :
    (runJob n job : M W Unit) ⊑ runJob m job :=
  M.le_discard (executeJob_le le job)

theorem stepJob_le (le : n ≤ m) :
    (stepJob n : M W (Option (Job × ReactionResult W))) ⊑ stepJob m := by
  intro s
  unfold stepJob
  split
  · exact .inr rfl
  · exact M.le_map _ (executeJob_le le _) _

/-- The job count and the step limit per activation can grow independently.
New jobs scheduled by a resumption are included in the recursive drain. -/
theorem drainJobs_le (le : n ≤ m) {i j : Nat} (budget : i ≤ j) :
    (drainJobs n i : M W Unit) ⊑ drainJobs m j := by
  induction i generalizing j with
  | zero =>
    intro s
    by_cases empty : s.jobs = #[]
    · rw [drainJobs_of_empty empty, drainJobs_of_empty empty]
      exact .inr rfl
    · exact .inl (by simp [drainJobs, Array.isEmpty_iff, empty])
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
    (done : drainJobs n budget s = .ok () t) : t.jobs = #[] ∧ t.microtaskErrors = #[] := by
  have finish {a : State W} (empty : a.jobs = #[]) (ok : finishCheckpoint a = .ok () t) :
      t.jobs = #[] ∧ t.microtaskErrors = #[] := by
    obtain ⟨clean, rfl⟩ := finishCheckpoint_ok_iff.mp ok
    exact ⟨empty, clean⟩
  induction budget generalizing s with
  | zero =>
    simp only [drainJobs] at done
    split at done
    · rename_i empty
      exact finish (Array.isEmpty_iff.mp empty) done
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
    (done : drainJobs n budget s = .ok () t) : t.jobs = #[] :=
  (drainJobs_clean done).1

/-- A normal result reported by the production machine has no queued jobs. -/
theorem normal_empty {p : Program} {d : Display} {t : State W}
    (done : runProgram W d n p = .ok () t) : t.jobs = #[] := by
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
