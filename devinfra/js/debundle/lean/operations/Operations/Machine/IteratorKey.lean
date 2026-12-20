module

public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.Machine.MachineStableIntrinsic

public section

namespace EsmSplit.Approaches.Operations.MachineIteratorKey

open CoreJS CoreJS.Machine

variable {w : World} {env : Env}

abbrev Stable (w : World) :=
  w.StableRead (.binding "Symbol") (.identity IntrinsicName.symbol)

/-- The iterator property is a well-known symbol in the modeled realm.
Only resolving the global binding needs a host promise. -/
theorem evaluates (native : Stable w) (s : State w) :
    Evaluates s env iteratorExpr 7 (.symbol (.wellKnown .iterator)) s := by
  refine Evaluates.member (Evaluates.stableBinding native (by decide)) ?_
  intro n
  change ((toKey (.str "iterator") >>= fun k =>
    match k with
    | .str name => hostMember IntrinsicName.symbol name
    | _ => unknown s!"a symbol property of host value %Symbol%") : M w Val) s = _
  have key : (toKey (.str "iterator") : M w PropertyKey) = pure (.str "iterator") := by rfl
  rw [M.bind_apply, key]
  change hostMember IntrinsicName.symbol "iterator" s = _
  have notObserved : observedHostProperty IntrinsicName.symbol "iterator" = false := by
    have differentPrefix : IntrinsicName.symbol.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    unfold observedHostProperty
    rw [differentPrefix]
    decide
  have iterator : WellKnownSymbol.ofMember? "iterator" = some .iterator := by decide
  simp only [hostMember, notObserved, Bool.false_eq_true, ↓reduceIte, beq_self_eq_true,
    symbolMember, iterator]
  rfl

theorem short (native : Stable w) (s : State w) (k : List Frame) (n : Nat) (low : n < 7) :
    Machine.run n (.expr env iteratorExpr,k) s = .fuel := by
  match n with
  | 0 | 1 | 2 | 3 => rfl
  | 4 | 5 | 6 =>
    have early (n : Nat) :
        Machine.run (n+4) (.expr env iteratorExpr,k) s =
          Machine.run n (.ret (.val (.host IntrinsicName.symbol)),.getBase env (.str "iterator") :: k) s :=
      Evaluates.stableBinding native (by decide) _ n
    rw [early]
    rfl
  | n+7 => omega

end EsmSplit.Approaches.Operations.MachineIteratorKey

end
