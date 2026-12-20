module

public import EsmSplit.CoreJS.Footprint.RegionFrame

public section

namespace CoreJS.StepWindow

variable {W : World} {ι α : Type} (run : List ι → M W Unit) (step : ι → M W α)
    (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us))

include cons

/-- Replace one step when the prefix establishes agreement at the reached state.
A failed prefix skips both alternatives; an abrupt replacement skips the suffix. -/
theorem sameAt (append : ∀ a b, run (a ++ b) = (run a >>= fun _ => run b))
    (pre tail : List ι) (a b : ι) (s : State W)
    (agree : ∀ t, run pre s = .ok () t → step a t = step b t) :
    run (pre ++ a :: tail) s = run (pre ++ b :: tail) s := by
  rw [append, append]
  simp only [M.bind_apply]
  cases h : run pre s with
  | ok _ t => simp only [cons, M.bind_apply, agree t h]
  | _ => rfl

/-- A block transports a replacement of an unobserved region through normal,
throw and unknown outcomes. Exhaustion and violated promises propagate unchanged. -/
theorem put (nil : run [] = pure ()) {r : Nat} {P : State W → Prop} {H : Array Obj} {C : Array Binding}
    (us : List ι)
    (keep : ∀ u ∈ us, ∀ s t v, P s → step u s = .ok v t → P t)
    (frame : ∀ u ∈ us, ∀ s, P s → step u (s.put r H C) = (step u s).put r H C)
    (s : State W) (hs : P s) : run us (s.put r H C) = (run us s).put r H C := by
  induction us generalizing s with
  | nil => rw [nil]; rfl
  | cons u us ih =>
    rw [cons]
    simp only [M.bind_apply, frame u List.mem_cons_self s hs]
    cases h : step u s with
    | ok v t =>
      exact ih (fun a ha => keep a (List.mem_cons_of_mem _ ha))
        (fun a ha => frame a (List.mem_cons_of_mem _ ha)) t (keep u List.mem_cons_self s t v hs h)
    | _ => rfl

end CoreJS.StepWindow

end
