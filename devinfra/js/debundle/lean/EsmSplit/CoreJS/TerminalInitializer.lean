module

public import EsmSplit.CoreJS.LinkedInitializer
public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

/-! Compose a terminal same-site initializer extraction with an already
checked graph layout. Successful states agree after clearing the private
row. The host cannot reach that row on a throw or stop. -/

namespace CoreJS.InitializerCallBody

open LinkedBehavior

/-- Transfer an observation of a non-fuel result across the checked
extraction. Accessibility is needed only on an actual projected ending. -/
private theorem CheckedInitializer.observes {current candidate : Program} {originalModules : List String}
    {q : Nat} (extraction : CheckedInitializer current candidate originalModules q) (w : World)
    (display : Display) (P : Res w Unit → Prop) (noFuel : ¬ P .fuel)
    (restore : ∀ r : Res w Unit, (r.put q #[] #[]).Accessible [] (Outside q) (fun _ => True) →
      (P (r.put q #[] #[]) ↔ P r)) :
    (∃ n, P (runProgram w display n current)) ↔ ∃ m, P (runProgram w display m candidate) := by
  constructor
  · rintro ⟨n, seen⟩
    have done : runProgram w display n current ≠ .fuel := fun h => noFuel (h ▸ seen)
    obtain ⟨m, same, _⟩ := (extraction.ends w display _).mp ⟨n, rfl, done⟩
    exact ⟨m, (restore _ (same ▸ extraction.sourceAccessible w display n)).mp (same ▸ seen)⟩
  · rintro ⟨m, seen⟩
    let r := runProgram w display m candidate
    have done : r ≠ .fuel := fun h => noFuel (h ▸ (show P r from seen))
    have finite : r.put q #[] #[] ≠ .fuel := by
      cases h : r with
      | fuel => exact (done h).elim
      | _ => simp [Res.put]
    obtain ⟨n, same, _⟩ := (extraction.ends w display _).mpr ⟨m, rfl, finite⟩
    have access := extraction.sourceAccessible w display n
    rw [same] at access
    exact ⟨n, same ▸ (restore r access).mpr seen⟩

/-- The raw candidate exposes the same uncaught exceptions. -/
theorem CheckedInitializer.throws {current candidate : Program} {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q) (worlds : World → Prop) :
    ThrowEquivalent worlds current candidate := by
  intro w _ display v out world view
  apply and_congr_right
  intro _
  exact extraction.observes w display (fun r => r.ThrowsWith v out world view) (by simp [Res.ThrowsWith])
    (fun _ access => Res.throwsWith_eraseRow access (unprotected_away q _).region v out world view)

/-- The raw candidate preserves the host's view at a model stop or an
uncaught engine error. Only the engine-error branch requires an empty FIFO. -/
theorem CheckedInitializer.stops {current candidate : Program} {originalModules : List String} {q : Nat}
    (extraction : CheckedInitializer current candidate originalModules q) (worlds : World → Prop) :
    StopEquivalent worlds current candidate := by
  intro w _ display out world view
  apply extraction.observes w display (fun r => r.StopsWith out world view) (by simp [Res.StopsWith])
  intro r access
  simp only [Res.stopsWith_iff, Res.unknownWith_eraseRow access (unprotected_away q _).region,
    Res.throwsWith_eraseRow access (unprotected_away q _).region]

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
