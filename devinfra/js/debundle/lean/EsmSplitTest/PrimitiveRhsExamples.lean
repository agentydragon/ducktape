module

public import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.PrimitiveRhs
meta import EsmSplit.CoreJS.PrimitiveRhs

public section

namespace CoreJS.PrimitiveRhs.Examples

variable {W : World}

def exampleEnv : Env :=
  ⟨[("x", ⟨1, 0⟩)], .undef, none⟩

def exampleState : State World.probe :=
  { initialState World.probe 1 [] with cells := #[#[], #[⟨none, true⟩]] }

def objectState : State World.probe :=
  { initialState World.probe 1 [] with cells := #[#[], #[⟨some (.obj ⟨0, 0⟩), true⟩]] }

/-- The special unresolvable `typeof` rule does not evaluate its operand. -/
theorem typeof_missing (s : State W) (n : Nat) :
    Machine.run (n + 2) (.expr ⟨[], .undef, none⟩ (.unary .typeof (.var "missing")), []) s =
      .ok (.val (.str "undefined")) s := by
  rfl

/-- A resolved, uninitialized binding still throws, without a write. -/
theorem typeof_uninitialized (n : Nat) :
    Machine.run (n + 2) (.expr exampleEnv (.unary .typeof (.var "x")), []) exampleState =
      .throw (.error .reference "cannot access 'x' before initialization") exampleState := by
  rfl

/-- Object-to-number coercion is unknown in CoreJS and preserves the state. -/
theorem object_coercion (n : Nat) :
    Machine.run (n + 3) (.expr exampleEnv (.unary .pos (.var "x")), []) objectState =
      .unknown (.model "an object is converted to a primitive") objectState := by
  rfl

theorem read_no_fuel (s : State W) :
    Machine.run 0 (.expr exampleEnv (.var "x"), []) s = .fuel := by
  rfl

/-- The skipped branch would throw if it were reached. -/
theorem and_short_circuit (s : State W) (n : Nat) :
    Machine.run (n + 4) (.expr ⟨[], .undef, none⟩ (.logical .and (.bool false) (.var "missing")), []) s =
      .ok (.val (.bool false)) s := by
  rfl

/-- Conditional evaluation skips the unselected read, which would throw. -/
theorem cond_skip (s : State W) (n : Nat) :
    Machine.run (n + 5) (.expr ⟨[], .undef, none⟩ (.cond (.bool true) (.num 2) (.var "missing")), []) s =
      .ok (.val (.num 2)) s := by
  rfl

theorem cond_throw (s : State W) (n : Nat) :
    Machine.run (n + 5) (.expr ⟨[], .undef, none⟩ (.cond (.bool false) (.num 2) (.var "missing")), []) s =
      .throw (.error .reference "missing is not defined") s := by
  rfl

#guard (check (fun _ => true) (.assign (.var "x") (.bool true))).isNone

end CoreJS.PrimitiveRhs.Examples

end
