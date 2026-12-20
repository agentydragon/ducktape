module

public import Operations.Machine.ReadWindow

public section

namespace EsmSplit.Approaches.Operations.MachineLiteralPeer

open CoreJS CoreJS.Machine

/-- A discarded expression touches no observable state. Its only successful
effect as a linked statement is to reset the allocation region. -/
@[expose] def Complete (u : LinkedUnit) (cost : Nat) : Prop :=
  ∀ (w : World) (s : State w) (n : Nat), MachineReadWindow.step n u s =
    if n < cost then .fuel else .ok .normal {s with region := 0}

/-- These are exactly the primitive literal expressions recognized by
`literalValue?`, including strings and booleans, but no allocating literals. -/
theorem literal {e : Expr} {v : Val} (env : Env) (id : Nat) (hit : e.literalValue? = some v) :
    Complete (id, .expr e, env) 4 := by
  intro w s n
  cases e <;> simp only [Expr.literalValue?, reduceCtorEq] at hit <;>
    (match n with | 0 | 1 | 2 | 3 | _+4 => rfl)

/-- The closed numeric comma expression from the refused schedule spends
three additional ticks before its second operand. -/
theorem comma (env : Env) (id : Nat) (a b : Float) :
    Complete (id, .expr (.seq (.num a) (.num b)), env) 7 := by
  intro w s n
  match n with
  | 0 | 1 | 2 | 3 | 4 | 5 | 6 | _+7 => rfl

/-- The exchanged pivot can have arbitrary effects above the literal's cost.
Below it, a throw, unknown, or violation would be visible only pivot-first.
Using the actual reached prefix preserves any effects in the suffix. -/
theorem cross (done_ : Complete u cost) (n : Nat) (pre suffix : List LinkedUnit)
    (pivot : LinkedUnit) {initial reached : State w}
    (here : ∀ t, Machine.runUnits n pre initial = .ok () t → t = reached)
    (low : n < cost → MachineReadWindow.step n pivot reached = .fuel ∨
      ∃ f t, MachineReadWindow.step n pivot reached = .ok f t) :
    Machine.runUnits n (pre ++ u :: pivot :: suffix) initial =
      Machine.runUnits n (pre ++ pivot :: u :: suffix) initial := by
  apply MachineReadWindow.cross n cost pre suffix u pivot here (done_ w reached n) _ low
  intro f t ok
  obtain ⟨_, _, rfl⟩ := inRegion_ok_state ok
  exact done_ w _ n

end EsmSplit.Approaches.Operations.MachineLiteralPeer
end
