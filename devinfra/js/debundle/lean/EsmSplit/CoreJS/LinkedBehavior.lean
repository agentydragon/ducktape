module

public import EsmSplit.CoreJS.CheckedLink
public import EsmSplit.CoreJS.EvalFuel
public import EsmSplit.CoreJS.Scope

@[expose] public section

namespace CoreJS

/-- The level a split proof requests from `ScheduleEquivalent`. Verdicts report
`Strength` instead: `Strength.allOutcomes` holds exactly when
`ScheduleEquivalent .allOutcomes` does. `normalCompletion` compares normal
endings only, which is weaker than `Strength.endings`, so it has no verdict
label. -/
inductive Guarantee where
  | allOutcomes
  | normalCompletion
  deriving DecidableEq

end CoreJS

namespace CoreJS.LinkedBehavior

/-- The same normal outcomes at any evaluator bound, including the full final
binding, heap, output and world state, under every presentation. A source that
throws before the pivot does not promise the candidate throws with an identical
partial state. -/
def NormalEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w,
    worlds w → ∀ display (final : State w),
      Ends w display source (.ok () final) ↔ Ends w display candidate (.ok () final)

/-- An exact schedule agrees at every evaluator bound, including abrupt or
unknown results and their states. A move proof can establish normal outcomes. -/
def ScheduleEquivalent (level : Guarantee) (worlds : World → Prop) (source candidate : Program) :
    Prop :=
  match level with
  | .allOutcomes =>
    ∀ w, worlds w → ∀ display n, runProgram w display n source = runProgram w display n candidate
  | .normalCompletion => NormalEquivalent worlds source candidate

theorem normalEquivalent_of_bounded {worlds : World → Prop} {source candidate : Program}
    (run :
      ∀ w,
        worlds w →
          ∀ display n (final : State w),
            runProgram w display n source = .ok () final ↔ runProgram w display n candidate = .ok () final) :
    NormalEquivalent worlds source candidate := by
  intro w hw display final
  constructor
  · rintro ⟨n, before, existsOutcome⟩
    exact ⟨n, (run w hw display n final).mp before, existsOutcome⟩
  · rintro ⟨n, after, existsOutcome⟩
    exact ⟨n, (run w hw display n final).mpr after, existsOutcome⟩

theorem ScheduleEquivalent.of_allOutcomes {worlds : World → Prop} {source candidate : Program}
    (requested : Guarantee) (runs : ScheduleEquivalent .allOutcomes worlds source candidate) :
    ScheduleEquivalent requested worlds source candidate := by
  cases requested with
  | allOutcomes => exact runs
  | normalCompletion =>
    exact normalEquivalent_of_bounded fun w hw display n _ => by rw [runs w hw display n]

/-- One shared normal final state in every allowed world gives the same successful final
states in both directions: a run has at most one result. -/
theorem normalEquivalent_of_shared {worlds : World → Prop} {source candidate : Program}
    (shared :
      ∀ w, worlds w → ∀ display,
        ∃ t : State w, Ends w display source (.ok () t) ∧ Ends w display candidate (.ok () t)) :
    NormalEquivalent worlds source candidate := by
  intro w hw display final
  obtain ⟨t, hs, hc⟩ := shared w hw display
  constructor
  · intro h
    cases Ends.unique h hs
    exact hc
  · intro h
    cases Ends.unique h hc
    exact hs

theorem run_after_link {p : Program} {w : World} {display : Display} (fuel : Nat)
    (checked : CheckedLink p w display) :
    runProgram w display fuel p = runUnits fuel (unitsOf checked.linked) checked.ready := by
  unfold runProgram
  rw [M.bind_apply, checked.equation]

theorem runUnits_capture (fuel : Nat) (us : List LinkedUnit) :
    (runUnits fuel (captureUnits us) : M w Unit) = runUnits fuel us := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [captureUnits, List.map_cons, runUnits, runUnit] at ih ⊢
    rw [capture_faithful fuel env stmt stmt.free (fun _ h => h), ih]

/-- Once the two real links agree on the hoisted state and the ordered captured
units, every bounded run agrees, including for unknown host behavior. -/
theorem run_eq_of_ordered_links {source candidate : Program} {w : World} (fuel : Nat)
    (sourceLink : CheckedLink source w display) (candidateLink : CheckedLink candidate w display)
    (ready : sourceLink.ready = candidateLink.ready)
    (schedule :
      captureUnits (unitsOf sourceLink.linked) = captureUnits (unitsOf candidateLink.linked)) :
    runProgram w display fuel source = runProgram w display fuel candidate := by
  rw [run_after_link fuel sourceLink, run_after_link fuel candidateLink, ready, ←
    runUnits_capture fuel (unitsOf sourceLink.linked), schedule, runUnits_capture]

theorem ScheduleEquivalent.mono {level : Guarantee} {worlds worlds' : World → Prop} {a b : Program}
    (h : ScheduleEquivalent level worlds a b) (sub : ∀ w, worlds' w → worlds w) :
    ScheduleEquivalent level worlds' a b := by
  cases level with
  | allOutcomes => exact fun w hw => h w (sub w hw)
  | normalCompletion => exact fun w hw => h w (sub w hw)

end CoreJS.LinkedBehavior

end
