module

public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

@[expose] public section

/-! What `Equivalent .endings` says about runs that end `unknown` or never end: nothing
beyond "the other program does not finish either". -/

namespace GuaranteeAudit

open CoreJS
open CoreJS.LinkedBehavior CoreJS.Machine CoreJS.Machine.Suspending
open CoreJS.LinkedBehavior.JobObservation

/-- A bounded run that neither completes normally nor throws: it ends `unknown`
or exhausts its bound. -/
def NoVerdict {W : World} : Res W Unit → Prop
  | .ok .. => False
  | .throw .. => False
  | .unknown .. => True
  | .fuel => True
  | .violated _ => True

/-- **Vacuity.** If, in every allowed world, neither program completes normally
or throws at any bound, `Equivalent .endings` holds, whatever either program prints or
does to the host before it stops. -/
theorem preserves_of_noVerdict {worlds : World → Prop} {source candidate : Program}
    (hs : ∀ w, worlds w → ∀ display n, NoVerdict (runProgram w display n source))
    (hc : ∀ w, worlds w → ∀ display n, NoVerdict (runProgram w display n candidate)) :
    Equivalent .endings worlds source candidate := by
  refine ⟨fun w hw display final => ?_, fun v w hw display obs => ?_⟩
  · constructor
    · rintro ⟨n, run, _⟩
      have := hs w hw display n
      rw [run] at this
      exact this.elim
    · rintro ⟨n, run, _⟩
      have := hc w hw display n
      rw [run] at this
      exact this.elim
  · have never {p : Program} (h : ∀ n, NoVerdict (runProgram w display n p)) :
        ¬ Reaches w display p (.user v) obs := by
      rintro ⟨r, ⟨n, run, _⟩, seen⟩
      have no := h n
      rw [run] at no
      cases r <;> simp [NoVerdict, Observes] at no seen
    exact iff_of_false (never (hs w hw display)) (never (hc w hw display))

/-- `Symbol.for` read from the intrinsic `Symbol` ends `unknown` in every world
and every state: the world is never consulted. -/
theorem symbolFor_unknown (W : World) (s : State W) :
    (symbolMember "for" : M W Val) s = .unknown (.model "a property of host value %Symbol%") s := by
  rfl

end GuaranteeAudit

end
