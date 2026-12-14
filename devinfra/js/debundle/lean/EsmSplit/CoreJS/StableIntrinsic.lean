module

public import EsmSplit.CoreJS.HostPremises
public import EsmSplit.CoreJS.StableIntrinsicDescriptor

@[expose] public section

namespace CoreJS

theorem World.StableRead.readObservedRef_eq_pure {w : World} {ref value} (h : w.StableRead ref value)
    (plain : modeledRealmAddr? value.val = none) : (readObservedRef ref : M w Val) = pure value.val := by
  have raw : (readHostRef ref : M w Val) = pure value.val := by
    funext s
    simp only [readHostRef, worldAnswer, World.observeRef, h]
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

/-- The property read is ECMAScript semantics (`intrinsicConstant?`), which
`hostMember` defines, rather than a host observation. -/
def constant (d : StableIntrinsic) : Bool :=
  !observedHostProperty d.binding.identity.handle d.property.key && d.binding.identity.handle != IntrinsicName.symbol &&
    intrinsicConstant? d.binding.identity.handle d.property.key == some d.property.value

/-- Neither observation changes host state. The binding must keep returning the
same receiver throughout initialization, including across retained units. A
`constant` descriptor premises only the binding read. -/
def Satisfied (d : StableIntrinsic) (w : World) : Prop :=
  w.StableRead (.binding d.binding.name) (.identity d.binding.identity.handle) ∧
    (d.constant = false → w.StableRead (.property d.binding.identity.handle d.property.key) d.property.value)

abbrev Worlds (ds : List StableIntrinsic) (w : World) : Prop :=
  ∀ d ∈ ds, d.Satisfied w

def assumption (d : StableIntrinsic) : String :=
  let result :=
    match d.property.value with
    | .identity name => s!"the stable host reference {name}"
    | .number bits => s!"the Number with binary64 bits {bits.toNat}"
    | .undef => "undefined"
  if d.constant then
    s!"{d.id}: Throughout initialization, reading the global binding {d.binding.name} returns the unreplaced intrinsic {d.binding.identity.handle} and has no observable effects. ({d.binding.identity.handle}.{d.property.key} is {result} by ECMAScript, which CoreJS models, so it is not a premise.)"
  else
    s!"{d.id}: Throughout initialization, reading the ambient binding {d.binding.name} returns {d.binding.identity.handle}, and reading its own data property {d.property.key} returns {result}; both reads have no observable effects."

def readExpr (d : StableIntrinsic) : Expr :=
  .get (.prim (.globalRef d.binding.name) []) (.str d.property.key)

/-- The ordinary property evaluator must dispatch this descriptor to the
world's receiver/key observation or to an ECMAScript constant, not to an
intrinsic method. -/
def dispatched (d : StableIntrinsic) : Bool :=
  observedHostProperty d.binding.identity.handle d.property.key || d.constant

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
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.binding.identity.handle) = none) (value : modeledRealmAddr? d.property.value.val = none) (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env d.readExpr = pure d.property.value.val := by
    have binding := hw.1.readObservedRef_eq_pure owner
    change
      (readObservedRef (.binding d.binding.name) >>= fun base => getProp (callFn _) base (.str d.property.key) :
          M w Val) =
        _
    rw [binding, pure_bind]
    change hostMember d.binding.identity.handle d.property.key = _
    exact member_ok hw route value

theorem evalRead {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.binding.identity.handle) = none) (value : modeledRealmAddr? d.property.value.val = none) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = outOfFuel ∨
      evalExpr (W := w) fuel env d.readExpr = pure d.property.value.val := by
  match fuel with
  | 0 | 1 | 2 => exact Or.inl rfl
  | n + 3 => exact Or.inr (evalRead_ok hw route owner value env n)

def readMatch (d : StableIntrinsic) : (e : Expr) → Option (PLift (e = d.readExpr))
  | .get (.prim (.globalRef name) []) (.str key) =>
    if h : name = d.binding.name ∧ key = d.property.key then
      some
        ⟨by
          rw [h.1, h.2]; rfl⟩
    else none
  | _ => none

/-- `binding.key(text)` with one string literal argument: a call of the method the descriptor reads. -/
def registryExpr (d : StableIntrinsic) (text : JSString) : Expr :=
  .callMethod (.prim (.globalRef d.binding.name) []) (.str d.property.key) [.str text]

theorem hostCall_symbolFor {w : World} (this : Val) (text : JSString) :
    (hostCall IntrinsicName.symbolFor this [.str text] : M w Val) = pure (.symbol (.registered text)) := by
  simp only [hostCall, symbolFor]
  rfl

/-- Through a premised `Symbol.for`, a call with a string literal is the registered symbol for that string, with no
effects: the registry is not state (`SymbolId.registered`). -/
theorem evalRegistry_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.binding.identity.handle) = none) (value : modeledRealmAddr? d.property.value.val = none)
    (registry : d.property.value = .identity IntrinsicName.symbolFor) (text : JSString)
    (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env (d.registryExpr text) = pure (.symbol (.registered text)) := by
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

def registryMatch (d : StableIntrinsic) :
    (e : Expr) → Option ((text : JSString) ×' e = d.registryExpr text)
  | .callMethod (.prim (.globalRef name) []) (.str key) [.str text] =>
    if h : name = d.binding.name ∧ key = d.property.key then
      some
        ⟨text, by
          rw [h.1, h.2]; rfl⟩
    else none
  | _ => none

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
  let ⟨owner⟩ ←
    if h : modeledRealmAddr? (.host d.binding.identity.handle) = none then some (PLift.up h) else none
  let ⟨route⟩ ←
    if h : d.dispatched = true then
      some (PLift.up h)
    else
      none
  let ⟨value⟩ ←
    if h : modeledRealmAddr? d.property.value.val = none then some (PLift.up h) else none
  if registry : d.property.value = .identity IntrinsicName.symbolFor then
    if let some ⟨text, eq⟩ := d.registryMatch e then
      return ⟨⟨fun w hw fuel env => by
          rw [eq]
          match fuel with
          | 0 | 1 | 2 => exact Or.inl rfl
          | n + 3 => exact Or.inr ⟨_, evalRegistry_ok hw route owner value registry text env n⟩,
        fun w hw fuel env h => by
          obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
          exact eq ▸ ⟨_, evalRegistry_ok hw route owner value registry text env n⟩⟩⟩
  if let some ⟨eq⟩ := d.readMatch e then
    return ⟨⟨fun w hw fuel env => eq ▸ (evalRead hw route owner value env fuel).imp_right (fun h => ⟨_, h⟩),
      fun w hw fuel env h => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
        exact eq ▸ ⟨_, evalRead_ok hw route owner value env n⟩⟩⟩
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
              rcases evalRead hw route owner value env (n + 1) with out | number
              · rw [out]; exact Or.inl rfl
              · rw [number, kind]; exact Or.inr ⟨_, rfl⟩,
        by
          intro w hw fuel env h
          rw [he, eq]
          obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 4 := ⟨fuel - 4, by omega⟩
          rw [show n + 4 = (n + 3) + 1 from rfl, evalExpr, evalRead_ok hw route owner value env n, kind]
          exact ⟨_, rfl⟩⟩⟩
  | _ =>
    none

end StableIntrinsic

end CoreJS

end
