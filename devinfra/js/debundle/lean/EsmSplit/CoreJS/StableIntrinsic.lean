module

public import EsmSplit.CoreJS.HostPremises
public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.StableIntrinsicRecognition

@[expose] public section

namespace CoreJS

namespace StableIntrinsic

theorem evalRead_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (direct : d.DirectRead) (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env d.readExpr = pure d.property.value.val := by
    obtain ⟨route, owner, value⟩ := direct
    have binding := hw.1.readObservedRef_eq_pure owner
    change
      (readObservedRef (.binding d.binding.name) >>= fun base => getProp (callFn _) base (.str d.property.key) :
          M w Val) =
        _
    rw [binding, pure_bind]
    change hostMember d.binding.identity.handle d.property.key = _
    exact member_ok hw route value

theorem evalRead {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (direct : d.DirectRead) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = outOfFuel ∨
      evalExpr (W := w) fuel env d.readExpr = pure d.property.value.val := by
  match fuel with
  | 0 | 1 | 2 => exact Or.inl rfl
  | n + 3 => exact Or.inr (evalRead_ok hw direct env n)

theorem hostCall_symbolFor {w : World} (this : Val) (text : JSString) :
    (hostCall IntrinsicName.symbolFor this [.str text] : M w Val) = pure (.symbol (.registered text)) := by
  rfl

/-- Through a premised `Symbol.for`, a call with a string literal is the registered symbol for that string, with no
effects: the registry is not state (`SymbolId.registered`). -/
theorem evalRegistry_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (direct : d.DirectRead)
    (registry : d.property.value = .identity IntrinsicName.symbolFor) (text : JSString)
    (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env (d.registryExpr text) = pure (.symbol (.registered text)) := by
  obtain ⟨route, owner, value⟩ := direct
  have binding := hw.1.readObservedRef_eq_pure owner
  change
    (readObservedRef (.binding d.binding.name) >>= fun base =>
        getProp (callFn (n + 2)) base (.str d.property.key) >>= fun callee =>
          callFn (n + 2) callee base [.str text] :
        M w Val) =
      _
  rw [binding, pure_bind]
  change
    (hostMember d.binding.identity.handle d.property.key >>= fun callee => callFn (n + 2) callee (.host d.binding.identity.handle) [.str text] :
        M w Val) =
      _
  rw [member_ok hw route value, pure_bind, registry]
  exact hostCall_symbolFor (.host d.binding.identity.handle) text

abbrev Evaluates (d : StableIntrinsic) (e : Expr) : Prop :=
  (∀ w, d.Satisfied w → ∀ fuel env, (evalExpr fuel env e : M w Val) = outOfFuel ∨
    ∃ value : Val, evalExpr (W := w) fuel env e = pure value) ∧
  ∀ w, d.Satisfied w → ∀ fuel env, 4 ≤ fuel →
    ∃ value : Val, evalExpr (W := w) fuel env e = pure value

/-- The recursive evaluator supplies its own bound for a structural match.
Number division uses the original operands and evaluator semantics. -/
theorem ValueShape.evaluate {d : StableIntrinsic} {e : Expr} (shape : ValueShape d e) :
    Evaluates d e := by
  cases shape with
  | registry direct registry text =>
    exact ⟨fun w hw fuel env => by
        match fuel with
        | 0 | 1 | 2 => exact Or.inl rfl
        | n + 3 => exact Or.inr ⟨_, evalRegistry_ok hw direct registry text env n⟩,
      fun w hw fuel env h => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
        exact ⟨_, evalRegistry_ok hw direct registry text env n⟩⟩
  | read direct =>
    exact ⟨fun w hw fuel env => (evalRead hw direct env fuel).imp_right (fun h => ⟨_, h⟩),
      fun w hw fuel env h => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
        exact ⟨_, evalRead_ok hw direct env n⟩⟩
  | divide direct kind denominator =>
    exact ⟨by
        intro w hw fuel env
        cases fuel with
        | zero => exact Or.inl rfl
        | succ n =>
          cases n with
          | zero => exact Or.inl rfl
          | succ n =>
            rw [evalExpr]
            rcases evalRead hw direct env (n + 1) with out | number
            · rw [out]; exact Or.inl rfl
            · rw [number, kind]; exact Or.inr ⟨_, rfl⟩,
      by
        intro w hw fuel env h
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 4 := ⟨fuel - 4, by omega⟩
        rw [show n + 4 = (n + 3) + 1 from rfl, evalExpr, evalRead_ok hw direct env n, kind]
        exact ⟨_, rfl⟩⟩

def evalValue? (d : StableIntrinsic) (e : Expr) : Option (PLift (Evaluates d e)) := do
  let ⟨shape⟩ ← d.recognize? e
  return ⟨shape.evaluate⟩

end StableIntrinsic

end CoreJS

end
