module

public import Operations.Machine.CallBoundary
public import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCallBoundary.Segment

open CoreJS

variable {w : World} {n : Nat} {us vs : List LinkedUnit} {s t : State w}
variable (a : Segment n us s) (b : Segment n vs t)

/-- Replace only the reached call. Operand evaluation has already spent
part of the statement budget. The suffix uses the production machine. -/
def invoke (dispatch : Nat → Call w) : Res w Unit :=
  a.resume (dispatch (a.request.spare + 3) a.request.callee .undef a.request.args)

/-- A handler may return in any successor state, including one with new jobs. -/
def SameReturns : Prop :=
  ∀ v u, a.resume (fun _ => .ok v u) = b.resume (fun _ => .ok v u)

/-- Matching destination cells and checked suffixes suffice even if the
handler overwrites the destination before returning. -/
theorem sameReturns_of_suffix
    (dest : a.request.env.vars.lookup a.request.dest = b.request.env.vars.lookup b.request.dest)
    (suffix : (Machine.runUnits (n+2) a.rest : M w Unit) = Machine.runUnits (n+2) b.rest) :
    a.SameReturns b := by
  intro v u
  simp only [resume, initVar, dest, suffix]
  rfl

private theorem resume_eq {f g : M w Val} (returns : a.SameReturns b)
    (reply : f a.request.state = g b.request.state) : a.resume f = b.resume g := by
  simp only [resume, M.bind_apply, reply]
  cases g b.request.state with
  | ok v u => exact returns v u
  | _ => rfl

/-- An arbitrary handler can report the remaining budget by throwing,
before either continuation runs. Equal operands and entry states alone
therefore do not suffice, even if every normal continuation agrees. -/
theorem invoke_iff (callee : a.request.callee = b.request.callee)
    (args : a.request.args = b.request.args) (state : a.request.state = b.request.state) :
    (∀ dispatch, a.invoke dispatch = b.invoke dispatch) ↔
      a.request.spare = b.request.spare ∧ a.SameReturns b := by
  constructor
  · intro all
    refine ⟨?_, fun v u => all (fun _ _ _ _ _ => .ok v u)⟩
    have probe := all (fun fuel _ _ _ => throwVal (.bool (decide (fuel = b.request.spare + 3))))
    simpa [invoke, resume, M.bind_apply, throwVal, state] using probe
  · rintro ⟨budget, returns⟩ dispatch
    apply resume_eq a b returns
    rw [budget, callee, args, state]

/-- Production dispatch can tolerate unequal budgets once the smaller
one finishes. Preserve all effects and propagate non-returning replies
without any assumption about the state they leave behind. -/
theorem production_le (callee : a.request.callee = b.request.callee)
    (args : a.request.args = b.request.args) (state : a.request.state = b.request.state)
    (le : a.request.spare ≤ b.request.spare) (finished : a.request.dispatch a.request.state ≠ .fuel)
    (returns : a.SameReturns b) :
    a.resume a.request.dispatch = b.resume b.request.dispatch := by
  apply resume_eq a b returns
  unfold Request.dispatch
  rw [← callee, ← args, ← state]
  exact Or.resolve_left ((Machine.Suspending.mono _ _ (Nat.add_le_add_right le 3)).call
    a.request.callee .undef a.request.args a.request.state) finished

end EsmSplit.Approaches.Operations.MachineCallBoundary.Segment

end
