import EsmSplit.CoreJS.EntryExports
import EsmSplit.CoreJS.Fuel
import EsmSplit.CoreJS.Scope

namespace CoreJS

inductive Guarantee where
  | allOutcomes
  | normalCompletion
  deriving DecidableEq

def Guarantee.label : Guarantee → String
  | .allOutcomes => "all-outcomes"
  | .normalCompletion => "normal-completion"

end CoreJS

namespace CoreJS.LinkedBehavior

/-- Both module graphs finish normally with the same entire state in each world, under each presentation. -/
def Equivalent (source candidate : Program) : Prop :=
  ∀ W display, ∃ t : State W, Ends W display source (.ok () t) ∧ Ends W display candidate (.ok () t)

/-- Convert a pair of bounded runs into a fuel-independent result. -/
theorem of_runs {source candidate : Program} (fuel : Nat)
    (runs :
      ∀ W display,
        ∃ t : State W,
          runProgram W display fuel source = .ok () t ∧ runProgram W display fuel candidate = .ok () t) :
    Equivalent source candidate := by
  intro W display
  obtain ⟨t, hs, hc⟩ := runs W display
  exact ⟨t, ⟨fuel, hs, by simp⟩, ⟨fuel, hc, by simp⟩⟩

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

def normal {W : World} : Res W Unit → Bool
  | .ok .. => true
  | _ => false

/-- Normal completion and execution equality share the source result during
kernel reduction in a symbolic world. -/
theorem of_evaluation {source candidate : Program} (fuel : Nat)
    (checks :
      ∀ W display,
        normal (runProgram W display fuel source) = true ∧
          runProgram W display fuel source = runProgram W display fuel candidate) :
    Equivalent source candidate := by
  apply of_runs fuel
  intro W display
  obtain ⟨h, eq⟩ := checks W display
  cases hs : runProgram W display fuel source with
  | ok _ t => exact ⟨t, rfl, eq.symm.trans hs⟩
  | _ => simp [hs, normal] at h

/-- Two normal probe executions with different final states cannot satisfy the
all-world linked behavior claim. `Ends.unique` transports each concrete result
to the shared state required by `Equivalent`. -/
theorem different_probe_states_refute_equivalence {w : World} {source candidate : Program}
    {fuel : Nat} {sourceState candidateState : State w}
    (sourceRun : runProgram w display fuel source = .ok () sourceState)
    (candidateRun : runProgram w display fuel candidate = .ok () candidateState)
    (different : sourceState ≠ candidateState) : ¬Equivalent source candidate := by
  intro equivalent
  obtain ⟨shared, sourceEnds, candidateEnds⟩ := equivalent w display
  have sourceProbeEnds : Ends w display source (.ok () sourceState) := ⟨fuel, sourceRun, by simp⟩
  have candidateProbeEnds : Ends w display candidate (.ok () candidateState) :=
    ⟨fuel, candidateRun, by simp⟩
  have sourceStateEq : sourceState = shared := by
    have sameResult := Ends.unique sourceProbeEnds sourceEnds
    injection sameResult with _ stateEq
  have candidateStateEq : candidateState = shared := by
    have sameResult := Ends.unique candidateProbeEnds candidateEnds
    injection sameResult with _ stateEq
  exact different (sourceStateEq.trans candidateStateEq.symm)

private def readExports (p : Program) (r : Res W (List (Module × Env))) :
    Option (List (Name × Addr)) :=
  match r with
  | .ok linked _ => (EntryExports.resolve p.entry linked).toOption
  | _ => none

/-- The entry's public names and the live cells the real linker binds them to. Linking never reads the
presentation, so the empty one stands for all. -/
def exports (W : World) (p : Program) : Option (List (Name × Addr)) :=
  readExports p (link p (initialState W p.regions []))

def SameExports (source candidate : Program) : Prop :=
  ∀ W, ∃ a b, exports W source = some a ∧ exports W candidate = some b ∧ a.Perm b

private def compareExports : Option (List (Name × Addr)) → Option (List (Name × Addr)) → Bool
  | some a, some b => decide (a.Perm b)
  | _, _ => false

def exportsMatch (W : World) (source candidate : Program) : Bool :=
  compareExports (exports W source) (exports W candidate)

theorem sameExports_of_match {source candidate : Program}
    (h : ∀ W, exportsMatch W source candidate = true) : SameExports source candidate := by
  intro W
  have yes := h W
  change compareExports (exports W source) (exports W candidate) = true at yes
  cases a : exports W source <;> cases b : exports W candidate <;>
    simp [a, b, compareExports] at yes
  exact ⟨_, _, rfl, rfl, yes⟩

theorem ends_iff {source candidate : Program} (h : Equivalent source candidate) (W : World)
    (display : Display) (r : Res W Unit) : Ends W display source r ↔ Ends W display candidate r := by
  obtain ⟨_, hs, hc⟩ := h W display
  constructor
  · intro hr
    exact hr.unique hs ▸ hc
  · intro hr
    exact hr.unique hc ▸ hs

/-- A successful link under presentation `display`, together with the resulting scopes and initial execution
state. -/
structure CheckedLink (p : Program) (w : World) (display : Display) where
  linked : List (Module × Env)
  ready : State w
  equation : link p (initialState w p.regions display) = .ok linked ready

/-- Match public names and live cells using previously checked linker output. -/
def exportsMatchFrom {w : World} {display : Display} {source candidate : Program}
    (before : CheckedLink source w display) (after : CheckedLink candidate w display) : Bool :=
  compareExports (EntryExports.resolve source.entry before.linked).toOption
    (EntryExports.resolve candidate.entry after.linked).toOption

theorem exportsMatch_from_checked {w : World} {source candidate : Program}
    (before : CheckedLink source w []) (after : CheckedLink candidate w []) :
    exportsMatch w source candidate = exportsMatchFrom before after := by
  unfold exportsMatch exports
  rw [before.equation, after.equation]
  rfl

theorem run_after_link {p : Program} {w : World} {display : Display} (fuel : Nat)
    (checked : CheckedLink p w display) :
    runProgram w display fuel p = runUnits fuel (unitsOf checked.linked) checked.ready := by
  unfold runProgram
  rw [M.bind_apply, checked.equation]

/-- Keep the unit identity, complete statement, receiver and bindings the statement uses. -/
def captureUnits (us : List LinkedUnit) : List LinkedUnit :=
  us.map fun (id, stmt, env) => (id, stmt, env.capture stmt.free)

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

end CoreJS.LinkedBehavior
