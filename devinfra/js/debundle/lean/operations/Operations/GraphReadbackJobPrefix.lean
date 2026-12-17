module

public import EsmSplit.CoreJS.JobSimulation
public import Operations.GraphReadbackContinuation
import EsmSplit.CoreJS.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReactionTrace

open CoreJS CoreJS.Machine

variable {w : World} {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
  {capture : State w → Addr → Bool} {before after : State w} {job : Job} {value : Val}

/-- Recover the checked machine transition from the graph's stricter
fulfillment check. No replay of the handler or resolver is needed. -/
theorem step_checked (ok : step fuel valid capture job before = .ok value after) :
    ∃ mid, stepExpectedJob fuel job before = .ok ⟨.ok value, mid, some .undef⟩ after := by
  by_cases head : before.jobs[0]? = some job
  case neg => simp [step, M.bind_apply, getState, head, unknown] at ok
  cases job
  case microtask => simp [step, M.bind_apply, getState, head, unknown] at ok
  case resolveThenable => simp [step, M.bind_apply, getState, head, unknown] at ok
  rename_i kind capability callback argument
  cases taken : checkReactionHead kind valid capture before with
  | ok record ready =>
    obtain ⟨promise, cap, handler, arg⟩ := record
    have sameReady := checkReactionHead_same taken
    subst ready
    simp [step, M.bind_apply, getState, head, taken, pure] at ok
    cases resolved : resolveReturn fuel kind cap handler arg before with
    | ok result settled =>
      cases read : getNonProxyObj promise settled with
      | ok obj last =>
        obtain ⟨_, _, rfl⟩ := getNonProxyObj_ok read
        by_cases slot : obj.promise = some (.fulfilled result)
        case neg =>
          simp [resolved, read, slot] at ok
          cases ok
        simp [resolved, read, slot] at ok
        obtain ⟨rfl, rfl⟩ := ok
        unfold resolveReturn at resolved
        obtain ⟨⟨completion, returned⟩, _, ran, done⟩ := bind_ok resolved
        cases completion <;> simp [pure, unknown] at done
        obtain ⟨rfl, rfl⟩ := done
        obtain ⟨checked, same, rfl⟩ := observeReaction_success ran
        obtain ⟨later, fifo, _⟩ := stepJob_some_iff.mp checked.ran
        rw [← Array.getElem?_toList, fifo, List.getElem?_cons_zero] at head
        refine ⟨returned, ?_⟩
        rw [← Option.some.inj head, ← same]
        exact stepExpectedJob_ok_iff.mpr ⟨checked.ran, checked.handlerQueue, checked.resolverQueue⟩
      | _ => simp [resolved, read] at ok
    | _ => simp [resolved] at ok
  | _ => simp [step, M.bind_apply, getState, head, taken, pure] at ok

/-- Every successful graph continuation is a prefix of the production
drain. The post-state is the actual graph result, including any pending jobs. -/
theorem steps_prefix {jobs : List Job} {observed : List (Val × State w)}
    (ok : steps fuel valid capture jobs before = .ok observed after) :
    runJobPrefix fuel jobs before = .ok () after := by
  induction jobs generalizing before observed with
  | nil =>
    rw [steps] at ok
    cases ok
    rfl
  | cons head rest ih =>
    rw [steps] at ok
    obtain ⟨value, mid, stepOk, tail⟩ := M.bind_snapshot_ok ok
    obtain ⟨vs, stop, more, done⟩ := bind_ok tail
    cases done
    obtain ⟨returned, checked⟩ := step_checked stepOk
    simp only [runJobPrefix, checked, Res.bindM]
    exact ih more

/-- The graph checker can seed a simulation at an exact startup match.
All public roots are supplied by the client. -/
theorem steps_match {jobs : List Job} {observed : List (Val × State w)}
    (roots : List Val) (ok : steps fuel valid capture jobs before = .ok observed after) :
    JobSimulation.Matches roots fuel (.ready jobs before) (.ready jobs before) :=
  JobSimulation.of_success roots (steps_prefix ok)

/-- Transfer the graph's checked prefix to a related machine at the
requested dispatch budget. A pending suffix keeps its captured cells
alive. The graph-specific preflight predicates need separate proofs. -/
theorem steps_transfer {jobs : List Job} {observed : List (Val × State w)} {other : State w}
    {roots : List Val} (ok : steps fuel valid capture jobs before = .ok observed after)
    (matched : JobSimulation.Matches roots fuel (.ready jobs before) (.ready jobs other)) :
    ∃ final, runJobPrefix fuel jobs other = .ok () final ∧ Interaction.Visible roots after final ∧
      (∀ budget, drainJobs fuel budget other =
        if jobs.length ≤ budget then drainJobs fuel (budget - jobs.length) final else .fuel) ∧
      (after.jobs ≠ #[] → drainJobs fuel jobs.length other = .fuel) := by
  obtain ⟨final, ran, seen⟩ := JobSimulation.transfer matched (steps_prefix ok)
  exact ⟨final, ran, seen, runJobPrefix_drain ran, fun pending =>
    (runJobPrefix_pending ran (seen.jobs ▸ pending)).1⟩

end EsmSplit.Approaches.Operations.ReactionTrace

end
