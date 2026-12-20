module

public import Operations.Machine.Segments

public section

namespace EsmSplit.Approaches.Operations.MachineReadWindow

open CoreJS

/-- Run a linked statement in its allocation region, exactly as in runUnits. -/
abbrev step (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt)

/-- Move a discarded read across one statement at a reached prefix. On success
the read only resets the allocation region. It must have the same behavior
after the other statement succeeds, but need not still read the same value.

Below the read's budget the other statement can return or exhaust; a throw,
refusal or contract violation would become visible in just one order. With
enough fuel all of those outcomes propagate with their actual state. -/
theorem cross (fuel cost : Nat) (pre suffix : List LinkedUnit) (reader pivot : LinkedUnit)
    {initial reached : State w}
    (here : ∀ mid, Machine.runUnits fuel pre initial = .ok () mid → mid = reached)
    (read : step fuel reader reached = if fuel < cost then .fuel else .ok .normal {reached with region := 0})
    (after : ∀ f t, step fuel pivot reached = .ok f t →
      step fuel reader t = if fuel < cost then .fuel else .ok .normal t)
    (low : fuel < cost → step fuel pivot reached = .fuel ∨ ∃ f t, step fuel pivot reached = .ok f t) :
    Machine.runUnits fuel (pre ++ reader :: pivot :: suffix) initial =
      Machine.runUnits fuel (pre ++ pivot :: reader :: suffix) initial := by
  apply MachineExchange.afterPrefix
  intro mid ran
  rw [here mid ran]
  change ((step fuel reader >>= fun _ => step fuel pivot >>= fun _ => Machine.runUnits fuel suffix) reached) =
    ((step fuel pivot >>= fun _ => step fuel reader >>= fun _ => Machine.runUnits fuel suffix) reached)
  have reset : step fuel pivot {reached with region := 0} = step fuel pivot reached := rfl
  by_cases short : fuel < cost
  · rcases low short with exhausted | ⟨f, t, ok⟩
    · simp only [M.bind_apply, read, short, ↓reduceIte, exhausted]
    · simp only [M.bind_apply, read, short, ↓reduceIte, ok, after f t ok]
  · simp only [M.bind_apply, read, short, ↓reduceIte, reset]
    cases result : step fuel pivot reached with
    | ok f t => simp only [after f t result, short, ↓reduceIte]
    | _ => rfl

end EsmSplit.Approaches.Operations.MachineReadWindow
end
