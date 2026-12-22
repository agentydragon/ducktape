module

public import EsmSplit.CoreJS.Observation.JobObservation

@[expose] public section

/-! Interactive observations of CoreJS continuations. The two sides need
not use the same cursor representation. Supply steps from the executions
being compared, and one reply contract independent of the implementation.
The relation concerns those steps; the link from a cursor to the installed
program is a separate obligation for each client. -/

namespace CoreJS.Interaction

open LinkedBehavior LinkedBehavior.JobObservation

structure Contract (Event Reply α : Type) where
  admits : Event → Reply → Prop
  resultRoots : α → List Val
  publicRoots : List Val := []

/-- The event must include the entire request (including receiver and
arguments). Roots additionally expose the heap under its values. A missing
successor means the corresponding reply cannot be serviced. -/
inductive Step (W : World) (Cursor Event Reply α : Type) where
  | ask (event : Event) (roots : List Val) (state : State W) (resume : Reply → Option Cursor)
  | finish (result : Res W α)

variable {W : World} {X Y Event Reply α : Type}

/-- Include host state, handed identities, output, queued jobs and their
reachable heap even when the event has no object arguments. -/
structure Visible (roots : List Val) (s t : State W) : Prop where
  microtaskErrors : s.microtaskErrors = t.microtaskErrors
  snapshot : JobObservation.snapshot s .undef = JobObservation.snapshot t .undef
  values : ∀ v ∈ roots, JobObservation.snapshot s v = JobObservation.snapshot t v
  errors : ∀ v ∈ s.microtaskErrors, JobObservation.snapshot s v = JobObservation.snapshot t v

variable {roots : List Val} {s t : State W}

theorem Visible.refl (roots : List Val) (s : State W) : Visible roots s s :=
  ⟨rfl, rfl, fun _ _ => rfl, fun _ _ => rfl⟩

theorem Visible.of_eq (h : s = t) : Visible roots s t := h ▸ .refl _ _

theorem Visible.jobs (h : Visible roots s t) : s.jobs = t.jobs :=
  congrArg Snapshot.jobs h.snapshot

theorem Visible.retained (h : Visible roots s t) : retainedView s = retainedView t :=
  congrArg Snapshot.retained h.snapshot

theorem Visible.world (h : Visible roots s t) : s.world = t.world :=
  congrArg Snapshot.world h.snapshot

/-- No rule admits an empty protocol at a request, an absent reply, a
model stop, an opaque engine diagnostic, a violation or exhausted fuel. -/
inductive Layer (c : Contract Event Reply α) (next : X → Y → Prop) :
    Step W X Event Reply α → Step W Y Event Reply α → Prop where
  | ok {a s t} (seen : Visible (c.resultRoots a ++ c.publicRoots) s t) :
      Layer c next (.finish (.ok a s)) (.finish (.ok a t))
  | raised {v : Val} {s t} (user : v.engineError = false) (seen : Visible (v :: c.publicRoots) s t) :
      Layer c next (.finish (.throw v s)) (.finish (.throw v t))
  | ask {e roots s t} {f : Reply → Option X} {g : Reply → Option Y}
      (seen : Visible (roots ++ c.publicRoots) s t) (live : ∃ r, c.admits e r)
      (resume : ∀ r, c.admits e r → ∃ x y, f r = some x ∧ g r = some y ∧ next x y) :
      Layer c next (.ask e roots s f) (.ask e roots t g)

variable {c : Contract Event Reply α} {x : X} {y : Y}
  {left : X → Step W X Event Reply α} {right : Y → Step W Y Event Reply α}

theorem Layer.mono {R S : X → Y → Prop} {a : Step W X Event Reply α} {b : Step W Y Event Reply α}
    (h : Layer c R a b) (lift : ∀ x y, R x y → S x y) : Layer c S a b := by
  cases h with
  | ok seen => exact .ok seen
  | raised user seen => exact .raised user seen
  | ask seen live resume =>
    refine .ask seen live fun r hr => ?_
    obtain ⟨x, y, hx, hy, hxy⟩ := resume r hr
    exact ⟨x, y, hx, hy, lift x y hxy⟩

/-- At depth zero we still inspect the boundary and require each
admissible reply to have a continuation. We do not inspect its next
boundary until depth one. Depth counts replies, never evaluator fuel. -/
def At (c : Contract Event Reply α) (left : X → Step W X Event Reply α)
    (right : Y → Step W Y Event Reply α) : Nat → X → Y → Prop
  | 0, x, y => Layer c (fun _ _ => True) (left x) (right y)
  | n + 1, x, y => Layer c (At c left right n) (left x) (right y)

def Equivalent (c : Contract Event Reply α) (left : X → Step W X Event Reply α)
    (right : Y → Step W Y Event Reply α) (x : X) (y : Y) : Prop :=
  ∀ n, At c left right n x y

/-- Close all finite prefixes using a relation on the actual cursors. -/
theorem coinduct (R : X → Y → Prop)
    (step : ∀ x y, R x y → Layer c R (left x) (right y)) (initial : R x y) :
    Equivalent c left right x y := by
  intro n
  induction n generalizing x y with
  | zero => exact (step x y initial).mono fun _ _ _ => trivial
  | succ n ih => exact (step x y initial).mono fun _ _ h => ih h

theorem Equivalent.of_layer (h : Layer c (Equivalent c left right) (left x) (right y)) :
    Equivalent c left right x y := by
  intro n
  cases n with
  | zero => exact h.mono fun _ _ _ => trivial
  | succ n => exact h.mono fun _ _ child => child n

theorem Equivalent.ask {e roots s t} {f : Reply → Option X} {g : Reply → Option Y}
    (a : left x = .ask e roots s f) (b : right y = .ask e roots t g)
    (seen : Visible (roots ++ c.publicRoots) s t) (live : ∃ r, c.admits e r)
    (resume : ∀ r, c.admits e r →
      ∃ x' y', f r = some x' ∧ g r = some y' ∧ Equivalent c left right x' y') :
    Equivalent c left right x y := by
  apply of_layer
  rw [a, b]
  exact .ask seen live resume

theorem Equivalent.finish {a b}
    (h : Equivalent c left right x y) (l : left x = .finish a) (r : right y = .finish b) :
    Layer c (fun _ _ => True) (.finish a : Step W X Event Reply α)
      (.finish b : Step W Y Event Reply α) := by
  have h₀ := h 0
  rw [At, l, r] at h₀
  exact h₀

end CoreJS.Interaction

end
