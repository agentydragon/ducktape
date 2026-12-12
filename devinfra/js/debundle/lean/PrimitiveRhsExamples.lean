module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.PrimitiveRhs
meta import EsmSplit.CoreJS.PrimitiveRhs

namespace CoreJS.PrimitiveRhs

variable {W : World}

private def exampleEnv : Env :=
  ⟨[("x", ⟨1, 0⟩)], .undef, none⟩

private def exampleState : State World.probe :=
  { initialState World.probe 1 [] with cells := #[#[], #[⟨none, true⟩]] }

private def objectState : State World.probe :=
  { initialState World.probe 1 [] with cells := #[#[], #[⟨some (.obj ⟨0, 0⟩), true⟩]] }

/-- The special unresolvable `typeof` rule does not evaluate its operand. -/
example (s : State W) :
    evalExpr 1 ⟨[], .undef, none⟩ (.unary .typeof (.var "missing")) s =
      .ok (.str "undefined") s := by
  rfl

/-- A resolved, uninitialized binding still throws, without a write. -/
example :
    evalExpr 1 exampleEnv (.unary .typeof (.var "x")) exampleState =
      .throw (.error .reference "cannot access 'x' before initialization") exampleState := by
  rfl

/-- Object-to-number coercion is unknown in CoreJS and preserves the state. -/
example :
    evalExpr 2 exampleEnv (.unary .pos (.var "x")) objectState =
      .unknown (.model "an object is converted to a primitive") objectState := by
  rfl

example (s : State W) : evalExpr 0 exampleEnv (.var "x") s = .fuel := by rfl

/-- The skipped branch would throw if it were reached. -/
example (s : State W) :
    evalExpr 2 ⟨[], .undef, none⟩ (.logical .and (.bool false) (.var "missing")) s =
      .ok (.bool false) s := by
  rfl

/-- Conditional evaluation skips the unselected read, which would throw. -/
example (s : State W) :
    evalExpr 2 ⟨[], .undef, none⟩ (.cond (.bool true) (.num 2) (.var "missing")) s =
      .ok (.num 2) s := by
  rfl

example (s : State W) :
    evalExpr 2 ⟨[], .undef, none⟩ (.cond (.bool false) (.num 2) (.var "missing")) s =
      .throw (.error .reference "missing is not defined") s := by
  rfl

#guard (check (fun _ => true) (.assign (.var "x") (.bool true))).isNone

end CoreJS.PrimitiveRhs
