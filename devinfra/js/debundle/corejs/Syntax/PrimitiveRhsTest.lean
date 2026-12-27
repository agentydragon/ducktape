module

public import CoreJS.Machine.Basic
import CoreJS.Syntax.PrimitiveRhs
meta import CoreJS.Syntax.PrimitiveRhs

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
  change Res.throw (.error .reference s!"cannot access '{bindingSpelling "x"}' before initialization") exampleState = _
  have h : "x".startsWith ":local:" = false := String.startsWith_string_eq_false_iff.mpr (by decide)
  rw [bindingSpelling, h]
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
  change Res.throw (.error .reference s!"{bindingSpelling "missing"} is not defined") s = _
  have h : "missing".startsWith ":local:" = false := String.startsWith_string_eq_false_iff.mpr (by decide)
  rw [bindingSpelling, h]
  rfl

#guard (check (fun _ => true) (.assign (.var "x") (.bool true))).isNone

end CoreJS.PrimitiveRhs.Examples

end
