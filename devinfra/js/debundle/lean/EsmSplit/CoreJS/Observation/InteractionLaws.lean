module

public import EsmSplit.CoreJS.Observation.Interaction

@[expose] public section

/-! Composition and trace adequacy of the interactive relation. -/

namespace CoreJS.Interaction

variable {W : World} {X Y Z Event Reply α : Type} {c : Contract Event Reply α}
  {roots : List Val} {s t u : State W} {x : X} {y : Y} {z : Z}
  {left : X → Step W X Event Reply α} {right : Y → Step W Y Event Reply α}
  {third : Z → Step W Z Event Reply α}

theorem Visible.symm (h : Visible roots s t) : Visible roots t s :=
  ⟨h.microtaskErrors.symm, h.snapshot.symm, fun _ hv => (h.values _ hv).symm,
    fun v hv => (h.errors v (by rw [h.microtaskErrors]; exact hv)).symm⟩

theorem Visible.trans (a : Visible roots s t) (b : Visible roots t u) : Visible roots s u :=
  ⟨a.microtaskErrors.trans b.microtaskErrors, a.snapshot.trans b.snapshot,
    fun v hv => (a.values v hv).trans (b.values v hv),
    fun v hv => (a.errors v hv).trans (b.errors v (by rw [← a.microtaskErrors]; exact hv))⟩

/-- The successor pair is fixed by the reply, independently of the
inspection depth. Thus each edge inherits *all* finite obligations. -/
theorem Equivalent.layer (h : Equivalent c left right x y) :
    Layer c (Equivalent c left right) (left x) (right y) := by
  have deeper (n) : Layer c (At c left right n) (left x) (right y) := h (n + 1)
  have now : Layer c (fun _ _ => True) (left x) (right y) := h 0
  generalize left x = a, right y = b at now deeper ⊢
  cases now with
  | ok seen => exact .ok seen
  | raised user seen => exact .raised user seen
  | ask seen live resume =>
    refine .ask seen live fun r hr => ?_
    obtain ⟨i, j, hi, hj, _⟩ := resume r hr
    refine ⟨i, j, hi, hj, fun n => ?_⟩
    cases deeper n with
    | ask _ _ all =>
      obtain ⟨i', j', hi', hj', good⟩ := all r hr
      cases Option.some.inj (hi.symm.trans hi')
      cases Option.some.inj (hj.symm.trans hj')
      exact good

theorem Equivalent.symm (h : Equivalent c left right x y) : Equivalent c right left y x := by
  refine coinduct (fun j i => Equivalent c left right i j) ?_ h
  intro j i pair
  have layer := pair.layer
  generalize left i = a, right j = b at layer ⊢
  cases layer with
  | ok seen => exact .ok seen.symm
  | raised user seen => exact .raised user seen.symm
  | ask seen live resume =>
    refine .ask seen.symm live fun r hr => ?_
    obtain ⟨i', j', hi, hj, good⟩ := resume r hr
    exact ⟨j', i', hj, hi, good⟩

private theorem compose {a : Step W X Event Reply α} {b : Step W Y Event Reply α}
    {d : Step W Z Event Reply α} {R : X → Y → Prop} {S : Y → Z → Prop}
    (ab : Layer c R a b) (bd : Layer c S b d) :
    Layer c (fun i k => ∃ j, R i j ∧ S j k) a d := by
  cases ab with
  | ok seen => cases bd with | ok seen' => exact .ok (seen.trans seen')
  | raised user seen => cases bd with | raised _ seen' => exact .raised user (seen.trans seen')
  | ask seen live resume =>
    cases bd with
    | ask seen' _ resume' =>
      refine .ask (seen.trans seen') live fun r hr => ?_
      obtain ⟨i, j, hi, hj, a⟩ := resume r hr
      obtain ⟨j', k, hj', hk, b⟩ := resume' r hr
      cases Option.some.inj (hj.symm.trans hj')
      exact ⟨i, k, hi, hk, j, a, b⟩

theorem Equivalent.trans (a : Equivalent c left right x y) (b : Equivalent c right third y z) :
    Equivalent c left third x z :=
  coinduct (fun i k => ∃ j, Equivalent c left right i j ∧ Equivalent c right third j k)
    (fun _ _ ⟨_, h, h'⟩ => compose h.layer h'.layer) ⟨y, a, b⟩

/-- A particular admissible answer selects equivalent successors and
the same request, even if the other side stores a different cursor. -/
theorem Equivalent.resume {e : Event} {f : Reply → Option X} {r : Reply}
    (h : Equivalent c left right x y) (hit : left x = .ask e roots s f)
    (allowed : c.admits e r) :
    ∃ t g x' y', right y = .ask e roots t g ∧ Visible (roots ++ c.publicRoots) s t ∧
      f r = some x' ∧ g r = some y' ∧ Equivalent c left right x' y' := by
  have layer := h.layer
  rw [hit] at layer
  generalize right y = b at layer ⊢
  cases layer with
  | ask seen _ resume =>
    obtain ⟨i, j, hi, hj, pair⟩ := resume _ allowed
    exact ⟨_, _, i, j, rfl, seen, hi, hj, pair⟩

/-- Even the shortest observation rejects an absent branch. -/
theorem missing_reply {e : Event} {f : Reply → Option X} {r : Reply}
    (hit : left x = .ask e roots s f) (allowed : c.admits e r) (missing : f r = none) :
    ¬At c left right 0 x y := by
  intro h
  rw [At, hit] at h
  generalize right y = b at h
  cases h with
  | ask _ _ resume =>
    obtain ⟨_, _, hi, _⟩ := resume _ allowed
    rw [missing] at hi
    contradiction

/-- A finite history, with no terminal assumption at its frontier. -/
inductive Walk (c : Contract Event Reply α) (step : X → Step W X Event Reply α) :
    X → List (Event × Reply) → List (List Val × State W) → X → Prop where
  | nil {x : X} : Walk c step x [] [] x
  | cons {x x' z : X} {e : Event} {roots : List Val} {s : State W} {f r path states}
      (request : step x = .ask e roots s f)
      (allowed : c.admits e r) (edge : f r = some x') (tail : Walk c step x' path states z) :
      Walk c step x ((e, r) :: path) ((roots, s) :: states) z

inductive SameHistory (c : Contract Event Reply α) :
    List (List Val × State W) → List (List Val × State W) → Prop where
  | nil : SameHistory c [] []
  | cons {roots : List Val} {s t : State W} {xs ys}
      (seen : Visible (roots ++ c.publicRoots) s t) (tail : SameHistory c xs ys) :
      SameHistory c ((roots, s) :: xs) ((roots, t) :: ys)

/-- Every reached history has a matching one, preserving its observable
states and all remaining obligations. Apply to h.symm for the converse. -/
theorem Equivalent.walk {path states x'} (h : Equivalent c left right x y)
    (run : Walk c left x path states x') :
    ∃ states' y', Walk c right y path states' y' ∧
      SameHistory c states states' ∧ Equivalent c left right x' y' := by
  induction run generalizing y with
  | nil => exact ⟨[], y, .nil, .nil, h⟩
  | cons request allowed edge _ ih =>
    obtain ⟨_, _, i, j, eq, seen, hi, hj, pair⟩ := h.resume request allowed
    cases Option.some.inj (hi.symm.trans edge)
    obtain ⟨states', y', run', same, good⟩ := ih pair
    exact ⟨_ :: states', y', .cons eq allowed hj run', .cons seen same, good⟩

end CoreJS.Interaction

end
