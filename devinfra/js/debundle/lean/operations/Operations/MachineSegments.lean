module

public import Operations.OrderedExecution

public section

/-! Direct calls and exchanges both split linked runs at a reached prefix
and compare the remaining units. Neither step needs a swap rule. -/

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

theorem append (fuel : Nat) (pre tail : List LinkedUnit) :
    (Machine.runUnits fuel (pre ++ tail) : M w Unit) =
      (Machine.runUnits fuel pre >>= fun _ => Machine.runUnits fuel tail) := by
  induction pre with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.cons_append, Machine.runUnits, ih, bind_assoc]

/-- The same linked prefix may stop or leave a pending reaction. Only
compare the suffixes in the state actually reached at this fuel. -/
theorem afterPrefix (fuel : Nat) (s : State w) (pre us vs : List LinkedUnit)
    (same : ∀ mid, Machine.runUnits fuel pre s = .ok () mid →
      Machine.runUnits fuel us mid = Machine.runUnits fuel vs mid) :
    Machine.runUnits fuel (pre ++ us) s = Machine.runUnits fuel (pre ++ vs) s := by
  rw [append, append, M.bind_apply, M.bind_apply]
  cases ran : Machine.runUnits fuel pre s with
  | ok u mid => cases u; exact same mid ran
  | _ => rfl

abbrev EqualRuns (us vs : List LinkedUnit) :=
  ∀ (w : World) n, (Machine.runUnits (n+2) us : M w Unit) = Machine.runUnits (n+2) vs

/-- The unchanged suffix and the result of replaying a script must both
agree with the target's captures and support its scope changes. -/
structure Ordered (us vs : List LinkedUnit) : Prop where
  same : SameUnits us vs
  scopes : OrderedMachine.compatible us vs = true

theorem Ordered.runs {us vs : List LinkedUnit} (proof : Ordered us vs) : EqualRuns us vs :=
  fun _ n => OrderedMachine.runTwo proof.same proof.scopes n

def checkOrdered (us vs : List LinkedUnit) : Except String (PLift (Ordered us vs)) := do
  let some ⟨same⟩ := sameUnits? us vs | throw "changed suffix"
  if ok : OrderedMachine.compatible us vs then
    return ⟨same, ok⟩
  else throw "unsupported suffix scope"

end EsmSplit.Approaches.Operations.MachineExchange

end
