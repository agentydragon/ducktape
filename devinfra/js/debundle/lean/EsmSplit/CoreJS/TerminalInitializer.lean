module

public import EsmSplit.CoreJS.LinkedInitializer
public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

/-! Compose a terminal same-site initializer extraction with an already
checked graph layout. Successful states agree after clearing the private
row. The host cannot reach that row on a throw or stop. -/

namespace CoreJS.InitializerCallBody

open LinkedBehavior

private theorem State.restoreErasedRow {w : World} (s : State w) (q : Nat) :
    (s.put q #[] #[]).put q (s.heap[q]?.getD #[]) (s.cells[q]?.getD #[]) = s := by
  rw [State.put_put]
  cases s
  simp only [State.put, set!_same rfl]

private theorem viewAfterErasing {w : World} {s t : State w} {q : Nat} {v : Val}
    (erased : t.put q #[] #[] = s) (access : Access [] (Outside q) s) (safe : SafeVal (Outside q) v) :
    View t v = View s v := by
  have view := view_put access safe (unprotected_away q _).region (t.heap[q]?.getD #[]) (t.cells[q]?.getD #[])
  rw [← erased, State.restoreErasedRow] at view
  exact view.trans (congrArg (fun state => View state v) erased)

/-- The raw candidate exposes the same uncaught values, engine errors included.
The erased row cannot be reached from the handed objects or the thrown value. -/
private theorem CheckedInitializer.thrown {current candidate : Program} {originalModules : List String}
    {q : Nat} (extraction : CheckedInitializer current candidate originalModules q) (w : World)
    (display : Display) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) :
    (∃ n t, runProgram w display n current = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧
        View t v = view) ↔
      ∃ n t, runProgram w display n candidate = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧
        View t v = view := by
  constructor
  · rintro ⟨n, s, run, outEq, worldEq, jobsEq, viewEq⟩
    obtain ⟨m, erased, _⟩ := (extraction.ends w display (.throw v s)).mp ⟨n, run, by simp⟩
    cases candidateRun : runProgram w display m candidate with
    | throw v' t =>
      simp only [candidateRun, Res.put, Res.throw.injEq] at erased
      obtain ⟨rfl, erased⟩ := erased
      have sourceAccess := extraction.sourceAccessible w display n
      rw [run] at sourceAccess
      exact ⟨m, t, candidateRun, (congrArg State.out erased).trans outEq,
        (congrArg State.world erased).trans worldEq, (congrArg State.jobs erased).trans jobsEq,
        (viewAfterErasing erased sourceAccess.2 sourceAccess.1).trans viewEq⟩
    | ok | unknown | fuel | violated => simp [candidateRun, Res.put] at erased
  · rintro ⟨m, t, run, outEq, worldEq, jobsEq, viewEq⟩
    obtain ⟨n, sourceRun, _⟩ := (extraction.ends w display (.throw v (t.put q #[] #[]))).mpr
      ⟨m, by rw [run]; rfl, by simp⟩
    have sourceAccess := extraction.sourceAccessible w display n
    rw [sourceRun] at sourceAccess
    exact ⟨n, t.put q #[] #[], sourceRun, outEq, worldEq, jobsEq,
      (viewAfterErasing rfl sourceAccess.2 sourceAccess.1).symm.trans viewEq⟩

/-- The raw candidate exposes the same uncaught exceptions. -/
theorem CheckedInitializer.throws {current candidate : Program} {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q) (worlds : World → Prop) :
    ThrowEquivalent worlds current candidate :=
  fun w _ display v out world view => and_congr_right fun _ => extraction.thrown w display v out world view

/-- The raw candidate preserves the host's view at a model stop. The stop's
diagnostic reason is not part of this observation. -/
private theorem CheckedInitializer.unknown {current candidate : Program} {originalModules : List String}
    {q : Nat} (extraction : CheckedInitializer current candidate originalModules q) (w : World)
    (display : Display) (out : Array String) (world : Host w) (view : HeapNode → Option (Obj ⊕ Binding)) :
    (∃ n why t, runProgram w display n current = .unknown why t ∧ t.out = out ∧ t.world = world ∧
        View t .undef = view) ↔
      ∃ n why t, runProgram w display n candidate = .unknown why t ∧ t.out = out ∧ t.world = world ∧
        View t .undef = view := by
  constructor
  · rintro ⟨n, why, s, run, outEq, worldEq, viewEq⟩
    obtain ⟨m, erased, _⟩ := (extraction.ends w display (.unknown why s)).mp ⟨n, run, by simp⟩
    cases candidateRun : runProgram w display m candidate with
    | unknown why' t =>
      simp only [candidateRun, Res.put, Res.unknown.injEq] at erased
      obtain ⟨rfl, erased⟩ := erased
      have sourceAccess := extraction.sourceAccessible w display n
      rw [run] at sourceAccess
      exact ⟨m, why', t, candidateRun, (congrArg State.out erased).trans outEq,
        (congrArg State.world erased).trans worldEq,
        (viewAfterErasing erased sourceAccess (fun _ noNode => by cases noNode)).trans viewEq⟩
    | ok | throw | fuel | violated => simp [candidateRun, Res.put] at erased
  · rintro ⟨m, why, t, run, outEq, worldEq, viewEq⟩
    obtain ⟨n, sourceRun, _⟩ := (extraction.ends w display (.unknown why (t.put q #[] #[]))).mpr
      ⟨m, by rw [run]; rfl, by simp⟩
    have sourceAccess := extraction.sourceAccessible w display n
    rw [sourceRun] at sourceAccess
    exact ⟨n, why, t.put q #[] #[], sourceRun, outEq, worldEq,
      (viewAfterErasing rfl sourceAccess (fun _ noNode => by cases noNode)).symm.trans viewEq⟩

/-- The raw candidate preserves the host's view at a stop: a model stop or an
uncaught engine error. -/
theorem CheckedInitializer.stops {current candidate : Program} {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q) (worlds : World → Prop) :
    StopEquivalent worlds current candidate := by
  intro w _ display out world view
  rw [stopsWith_iff, stopsWith_iff]
  exact or_congr (extraction.unknown w display out world view)
    (exists_congr fun kind => exists_congr fun msg =>  extraction.thrown w display (.error kind msg) out world view)

/-- The strongest observable guarantees available after a private initializer
extraction applied as the last operation. Successful completion compares
the original state with the candidate state after erasing exactly row `q`.
Throws and stops retain their ordinary, unprojected host observations. -/
structure TerminalGuarantee (strength : Strength) (worlds : World → Prop)
    (source candidate : Program) (q : Nat) : Prop where
  normal : ∀ w, worlds w → ∀ display final,
    Ends w display source (.ok () final) ↔ EndsWithoutRow w display candidate q (.ok () final)
  throws : ThrowEquivalent worlds source candidate
  stops : strength ≠ .endings → StopEquivalent worlds source candidate
  exactResults : strength = .allOutcomes → ∀ w, worlds w → ∀ display result,
    Ends w display source result ↔ EndsWithoutRow w display candidate q result

/-- Compose through exactly the linked program checked by the preceding
layout. Only a prior all-runs proof permits comparison of arbitrary
non-fuel outcomes after projecting the helper row. -/
theorem CheckedInitializer.compose {strength : Strength} {worlds : World → Prop}
    {source current candidate : Program} {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q)
    (prior : strength.Holds worlds source current) :
    TerminalGuarantee strength worlds source candidate q where
  normal w hw display final :=
    (prior.preserves.1 w hw display final).trans (extraction.ends w display (.ok () final))
  throws w hw display v out world view :=
    (prior.preserves.2 w hw display v out world view).trans (extraction.throws worlds w hw display v out world view)
  stops stopsKnown := by
    have priorStops : StopEquivalent worlds source current := by
      cases strength with
      | allOutcomes => exact stopEquivalent_of_runs prior
      | upToStop => exact prior.2
      | endings => exact False.elim (stopsKnown rfl)
    exact priorStops.trans (extraction.stops worlds)
  exactResults exactKnown w hw display result := by
    subst strength
    refine Iff.trans ?_ (extraction.ends w display result)
    unfold Ends
    simp only [prior w hw display]

end CoreJS.InitializerCallBody
