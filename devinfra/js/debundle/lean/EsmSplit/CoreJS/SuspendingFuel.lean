module

public import EsmSplit.CoreJS.MachineFuel
public import EsmSplit.CoreJS.MachineJob

@[expose] public section

namespace CoreJS.Machine.Suspending

variable {W : World} {n m : Nat}

/-- A pause installs the same pair of handlers with the same frames. Both
settlement and suspension depend only on the result of the activation. -/
private theorem activation_le (ih : Mono W n m true true) (promise : Addr) (c : Config) :
    (asyncActivation (call true n) (run true n) promise c : M W Val) ⊑ asyncActivation (call true m) (run true m) promise c := by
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

private theorem localCall_le (ih : Mono W n m true true) (f : Func) (closed : Env) (receiver : Val)
    (args : List Val) :
    (suspendingLocalCall (call true n) (run true n) f closed receiver args : M W Val) ⊑
      suspendingLocalCall (call true m) (run true m) f closed receiver args := by
  unfold suspendingLocalCall ordinaryCallBody
  repeat' first
    | exact activation_le ih _ _
    | exact (AsyncPrefix.complete_approx (Call.le.approx ih.call) _ _).le
    | machine_mono_part ih
    | mono_step

private theorem dispatch_le (ih : Mono W n m true true) (callee receiver : Val) (args : List Val) :
    (dispatch true (call true n) (run true n) (converse true n) callee receiver args : M W Val) ⊑
      dispatch true (call true m) (run true m) (converse true m) callee receiver args := by
  refine M.le_bind (M.le_refl (continuation? callee)) ?_
  rintro (_ | ⟨frames, promise, rejected⟩)
  · unfold dispatchCall dispatchCallWithDeferred hostInvoke
    dsimp only
    repeat' first | with_reducible exact localCall_le ih _ _ _ _ | machine_mono_part ih | mono_step
  · exact activation_le ih promise _

/-- Increasing the step bound preserves every non-fuel result, including
pauses and activation of a saved continuation by either reaction. -/
theorem mono : ∀ n m, n ≤ m → Mono W n m true true := by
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

theorem runUnits_le (le : n ≤ m) (units : List LinkedUnit) :
    (runUnits true n units : M W Unit) ⊑ runUnits true m units := by
  induction units with
  | nil => exact M.le_refl _
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    simp only [runUnits, inRegion, execStmt]
    repeat' first | exact ih | exact (mono n m le).run _ | mono_step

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
    cases j with
    | zero => exact .inr rfl
    | succ j =>
      simp only [drainJobs]
      split
      · rename_i empty
        simp [M.bind_apply, stepJob, Array.isEmpty_iff.mp empty, Res.le]
      · exact .inl rfl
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
    unfold finishCheckpoint at ok
    split at ok
    · rename_i clean
      cases ok
      exact ⟨empty, Array.isEmpty_iff.mp clean⟩
    · cases ok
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
    (done : runProgram true W d n p = .ok () t) : t.jobs = #[] := by
  simp only [runProgram, M.bind_apply] at done
  split at done
  · split at done
    · exact drainJobs_empty done
    all_goals contradiction
  all_goals contradiction

theorem fuel_mono {p : Program} {d : Display} {r : Res W Unit}
    (done : runProgram true W d n p = r) (nf : r ≠ .fuel) (le : n ≤ m) :
    runProgram true W d m p = r := by
  have more : (runProgram true W d n p).le (runProgram true W d m p) :=
    M.le_bind (M.le_refl (link p)) (fun linked =>
      M.le_bind (runUnits_le le (unitsOf linked)) (fun _ => drainJobs_le le le)) (initialState W p.regions d)
  exact (more.resolve_left (fun e => nf (done.symm.trans e))).symm.trans done

/-- An ending of the production runner includes the result of its job drain. -/
def Ends (w : World) (d : Display) (p : Program) (r : Res w Unit) : Prop :=
  ∃ n, runProgram true w d n p = r ∧ r ≠ .fuel

theorem Ends.unique {p : Program} {d : Display} {r r' : Res W Unit}
    (a : Ends W d p r) (b : Ends W d p r') : r = r' := by
  obtain ⟨n, h, nf⟩ := a
  obtain ⟨m, h', nf'⟩ := b
  rw [← fuel_mono h nf (Nat.le_max_left n m), ← fuel_mono h' nf' (Nat.le_max_right n m)]

end CoreJS.Machine.Suspending

end
