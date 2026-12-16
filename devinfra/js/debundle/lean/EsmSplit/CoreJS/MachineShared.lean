module

public import EsmSplit.CoreJS.MachineSound

@[expose] public section

/-!
# A common prefix of the two machine semantics

The shared runner stops before a pause, a resume, or an async body
that the prefix evaluator splits. It admits synchronous async completions.
This is a sufficient check, including for calls through the host. It lets
existing synchronous exchange proofs justify the state at the beginning
of the drain. It never decides the outcome of a job.
-/

namespace CoreJS.Machine

variable {W : World} {n : Nat} {suspends : Bool}

private theorem shared_dispatch (ih : Mono W n n .shared suspends) (callee this : Val) (args : List Val) :
    (dispatch .shared (call .shared n) (run .shared n) (converse .shared n) callee this args : M W Val) ⊑
      dispatch suspends (call suspends n) (run suspends n) (converse suspends n) callee this args := by
  let localBody := sharedLocalCall (W := W) (call .shared n) (run .shared n)
  have regular (body : Func → Env → Val → List Val → M W Val)
      (agree : ∀ f closed receiver argv, localBody f closed receiver argv ⊑ body f closed receiver argv) :
      dispatchCall (fun x => x) localBody (converse .shared n) callee this args ⊑
        dispatchCall (fun x => x) body (converse suspends n) callee this args := by
    unfold dispatchCall dispatchCallWithDeferred hostInvoke
    dsimp only
    repeat' first | with_reducible exact agree _ _ _ _ | machine_mono_part ih | mono_step
  cases suspends with
  | true =>
    refine M.le_bind (M.le_refl (continuation? callee)) ?_
    rintro (_ | p)
    · apply regular
      intro f closed receiver argv
      simp only [localBody, sharedLocalCall, suspendingLocalCall]
      split
      · split
        · exact M.le_outOfFuel _
        unfold AsyncPrefix.invokeBody
        refine M.le_bind (M.le_refl _) fun promise => ?_
        intro s
        simp only [attempt, M.bind_apply]
        cases enterFunction f closed receiver argv .undef s with
        | ok env t =>
          simp only [asyncActivation, attempt, M.bind_apply]
          rcases ih.run (.stmts env f.body, []) t with stop | same
          · rw [stop]
            exact .inl rfl
          rw [same]
          cases run true n (.stmts env f.body, []) t with
          | ok r u =>
            cases r <;> try exact .inl rfl
            rename_i flow
            cases flow <;> first
            | exact .inr rfl
            | exact (AsyncPrefix.complete_approx (Call.le.approx ih.call) promise (.ok _)).le u
          | _ => exact .inr rfl
        | _ => exact .inr rfl
      · unfold ordinaryCallBody
        repeat' first | machine_mono_part ih | mono_step
    · exact M.le_outOfFuel _
  | false =>
    have h := regular (runLocalCall (call false n) fun env ss => run false n (.stmts env ss, []) >>= Ret.flow?) (by
      intro f closed receiver argv
      simp only [localBody, sharedLocalCall, runLocalCall]
      split
      · cases splitBody : splitAwait f.body with
        | some => exact M.le_outOfFuel _
        | none =>
          refine AsyncPrefix.invokeBody_le ih.call _ fun promise => M.le_bind (M.le_refl _) fun env => ?_
          simp only [runAsyncBody, splitBody, bind_assoc]
          refine M.le_bind (ih.run _) ?_
          intro ret
          cases ret <;> first | exact M.le_outOfFuel _ | exact M.le_refl _
      · unfold ordinaryCallBody
        repeat' first | machine_mono_part ih | mono_step)
    have pureCheck (s : State W) : ∃ reply, continuation? callee s = .ok reply s := by
      cases callee <;> try exact ⟨_, rfl⟩
      simp only [continuation?, M.bind_apply, getState]
      rename_i a
      cases (s.objAt a).bind (·.code) with
      | none => exact ⟨_, rfl⟩
      | some code => cases code <;> exact ⟨_, rfl⟩
    intro s
    obtain ⟨reply, checked⟩ := pureCheck s
    simp only [dispatch, M.bind_apply, checked]
    cases reply
    · exact h s
    · exact .inl rfl

theorem shared (suspends : Bool) (n : Nat) : Mono W n n .shared suspends := by
  induction n with
  | zero => exact ⟨fun _ _ _ => M.le_outOfFuel _, fun _ _ _ => M.le_outOfFuel _,
      fun _ _ _ => M.le_outOfFuel _, fun _ => M.le_outOfFuel _⟩
  | succ n ih =>
    refine ⟨fun f receiver args => ih.call_of_dispatch f receiver args
      (fun _ => shared_dispatch ih _ receiver args), ih.construct_succ, ih.converse_succ, ?_⟩
    intro c
    unfold Machine.run Config.stop?
    cases c.finished? (W := W) with
    | some => exact M.le_refl _
    | none =>
      cases c.pause? (W := W) with
      | some => exact M.le_outOfFuel _
      | none =>
        cases suspends <;> exact M.le_bind (step_le (ih.hooks (Nat.le_refl _)) c) ih.run

theorem sharedUnits (suspends : Bool) (n : Nat) (us : List LinkedUnit) :
    (runUnits .shared n us : M W Unit) ⊑ runUnits suspends n us := by
  induction us with
  | nil => exact M.le_refl _
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [runUnits, inRegion, execStmt]
    repeat' first | exact ih | exact (shared suspends n).run _ | mono_step

end CoreJS.Machine

end
