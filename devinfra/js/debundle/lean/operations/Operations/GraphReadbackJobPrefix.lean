module

public import EsmSplit.CoreJS.JobSimulation
public import Operations.GraphReadbackContinuation
public import Operations.GraphReadbackDelivery
import EsmSplit.CoreJS.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReactionTrace

open CoreJS CoreJS.Machine

variable {w : World} {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
  {capture : State w → Addr → Bool} {before after : State w} {job : Job} {value : Val}

/-- A preflight check may name the head differently from the record rebuilt
for dispatch. The machine's FIFO identifies them, including the capability. -/
theorem observe_checked {expected : Job} {msg : String} {completion : Except Val Val} {mid : State w}
    (head : before.jobs[0]? = some expected)
    (ran : observeReaction fuel job msg before = .ok (completion, mid) after) :
    stepExpectedJob fuel expected before = .ok ⟨completion, mid, some .undef⟩ after := by
  obtain ⟨checked, same, rfl⟩ := observeReaction_success ran
  obtain ⟨later, fifo, _⟩ := stepJob_some_iff.mp checked.ran
  rw [← Array.getElem?_toList, fifo, List.getElem?_cons_zero] at head
  rw [← Option.some.inj head, ← same]
  exact stepExpectedJob_ok_iff.mpr ⟨checked.ran, checked.handlerQueue, checked.resolverQueue⟩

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
        exact ⟨returned, observe_checked head ran⟩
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

namespace EsmSplit.Approaches.Operations.RetainedDelivery

open CoreJS

/-- The waiting job may fulfill or reject. Both outcomes preserve the actual
handler state and the FIFO checked by the dispatching machine. -/
theorem step_checked {w : World} {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {bound : State w → BoundFunctions.State} {target : Target} {waiting : Job}
    {before mid after : State w} {completion : Except Val Val}
    (head : before.jobs[0]? = some waiting)
    (kept : retained (bound before) target before = true)
    (ok : step fuel valid bound target waiting before = .ok (completion, mid) after) :
    Machine.stepExpectedJob fuel waiting before = .ok ⟨completion, mid, some .undef⟩ after := by
  simp [step, M.bind_apply, getState, head, kept, pure] at ok
  split at ok <;> try contradiction
  rename_i record ready taken
  obtain ⟨promise, cap, handler, arg⟩ := record
  have sameReady := checkReactionHead_same taken
  subst ready
  by_cases same : promise = target.promise
  case neg => simp [same, M.bind_apply, unknown] at ok
  simp [same, M.bind_apply] at ok
  cases settled : settle fuel cap handler arg before with
  | ok pair reached =>
    obtain ⟨outcome, returned⟩ := pair
    cases read : getNonProxyObj target.promise reached with
    | ok obj last =>
      obtain ⟨_, _, rfl⟩ := getNonProxyObj_ok read
      suffices result : (outcome = completion ∧ returned = mid) ∧ last = after by
        obtain ⟨⟨rfl, rfl⟩, rfl⟩ := result
        exact ReactionTrace.observe_checked head settled
      cases outcome with
      | ok value =>
        by_cases slot : obj.promise = some (.fulfilled value)
        · simpa [settled, read, slot] using ok
        · simp [settled, read, slot] at ok
          cases ok
      | error reason =>
        by_cases slot : obj.promise = some (.rejected reason)
        · simpa [settled, read, slot] using ok
        · simp [settled, read, slot] at ok
          cases ok
    | _ => simp [settled, read] at ok
  | _ => simp [settled] at ok

end EsmSplit.Approaches.Operations.RetainedDelivery

end
