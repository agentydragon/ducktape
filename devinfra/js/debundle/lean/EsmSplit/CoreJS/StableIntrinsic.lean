module

public import EsmSplit.CoreJS.HostPremises
public import EsmSplit.CoreJS.Move
public import EsmSplit.CoreJS.StableIntrinsicDescriptor

@[expose] public section

namespace CoreJS

theorem World.StableRead.readObservedRef_eq_pure {w : World} {ref value} (h : w.StableRead ref value)
    (plain : modeledRealmAddr? value.val = none) : (readObservedRef ref : M w Val) = pure value.val := by
  have raw : (readHostRef ref : M w Val) = pure value.val := by
    funext s
    exact readHostRef_direct s (h s.world.state)
  have noFunction : (value.val == .host IntrinsicName.functionPrototypeToString) = false := by
    cases h : (value.val == .host IntrinsicName.functionPrototypeToString)
    · rfl
    · simp [modeledRealmAddr?, h] at plain
  have noInteger : integerViewRealmAddr? value.val = none := by
    cases h : integerViewRealmAddr? value.val with
    | none => rfl
    | some _ => simp [modeledRealmAddr?, h, noFunction, Option.orElse] at plain
  have noError : errorRealmAddr? value.val = none := by
    simpa [modeledRealmAddr?, noFunction, noInteger, Option.orElse] using plain
  simp only [readObservedRef, raw, pure_bind, noFunction, Bool.false_eq_true, if_false, noInteger, noError, Option.elim, ite_self]

namespace StableIntrinsic

theorem member_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true) (plain : modeledRealmAddr? d.property.value.val = none) :
    (hostMember d.binding.identity.handle d.property.key : M w Val) = pure d.property.value.val := by
  simp only [dispatched, Bool.or_eq_true] at route
  rcases route with observed | isConstant
  · have notConstant : d.constant = false := by simp [constant, observed]
    simp only [hostMember, observed, ↓reduceIte,
      (hw.2 notConstant).readObservedRef_eq_pure plain]
  · have parts := isConstant
    simp only [constant, Bool.and_eq_true, Bool.not_eq_true', bne_iff_ne, ne_eq,
      beq_iff_eq] at parts
    obtain ⟨⟨notObserved, notSymbol⟩, found⟩ := parts
    simp only [hostMember, notObserved, beq_iff_eq, notSymbol, found,
      Bool.false_eq_true, ↓reduceIte]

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

/-- Use existing evaluator semantics for division, after both operands have
been proved Numbers. No rewriting of the initializer or coercion is allowed. -/
def evalValue? (d : StableIntrinsic) (e : Expr) :
    Option
      (PLift
        ((∀ w,
          d.Satisfied w →
            ∀ fuel env,
              (evalExpr fuel env e : M w Val) = outOfFuel ∨
                ∃ value : Val, evalExpr (W := w) fuel env e = pure value) ∧
          ∀ w, d.Satisfied w → ∀ fuel env, 4 ≤ fuel →
            ∃ value : Val, evalExpr (W := w) fuel env e = pure value)) :=
  do
  let ⟨direct⟩ ← d.directRead?
  if registry : d.property.value = .identity IntrinsicName.symbolFor then
    if let some ⟨text, eq⟩ := d.registryMatch e then
      return ⟨⟨fun w hw fuel env => by
          rw [eq]
          match fuel with
          | 0 | 1 | 2 => exact Or.inl rfl
          | n + 3 => exact Or.inr ⟨_, evalRegistry_ok hw direct registry text env n⟩,
        fun w hw fuel env h => by
          obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
          exact eq ▸ ⟨_, evalRegistry_ok hw direct registry text env n⟩⟩⟩
  if let some ⟨eq⟩ := d.readMatch e then
    return ⟨⟨fun w hw fuel env => eq ▸ (evalRead hw direct env fuel).imp_right (fun h => ⟨_, h⟩),
      fun w hw fuel env h => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
        exact eq ▸ ⟨_, evalRead_ok hw direct env n⟩⟩⟩
  match he : e with
  | .binary .div left (.num denominator) =>
    match kind : d.property.value with
    | .identity _ | .undef =>
      none
    | .number bits =>
      let ⟨eq⟩ ← d.readMatch left
      return ⟨⟨by
          intro w hw fuel env
          rw [he, eq]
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
          rw [he, eq]
          obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 4 := ⟨fuel - 4, by omega⟩
          rw [show n + 4 = (n + 3) + 1 from rfl, evalExpr, evalRead_ok hw direct env n, kind]
          exact ⟨_, rfl⟩⟩⟩
  | _ =>
    none

end StableIntrinsic

end CoreJS

end
