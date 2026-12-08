import EsmSplit.CoreJS.StableIntrinsicDescriptor

namespace CoreJS

theorem World.StableRead.readObservedRef_eq_pure {w : World} {ref value} (h : w.StableRead ref value)
    (plain : modeledRealmAddr? value.val = none) : (readObservedRef ref : M w Val) = pure value.val := by
  have raw : (readHostRef ref : M w Val) = pure value.val := by
    funext s
    simp only [readHostRef, World.observeRef, h]
    rfl
  have noInteger : integerViewRealmAddr? value.val = none := by
    cases h : integerViewRealmAddr? value.val with
    | none => rfl
    | some _ => simp [modeledRealmAddr?, h, Option.orElse] at plain
  have noError : errorRealmAddr? value.val = none := by
    simpa [modeledRealmAddr?, noInteger, Option.orElse] using plain
  simp only [readObservedRef, raw, pure_bind, noInteger, noError, Option.elim, ite_self]

namespace StableIntrinsic

/-- The property read is ECMAScript semantics (`intrinsicConstant?`), which
`hostMember` defines, rather than a host observation. -/
def constant (d : StableIntrinsic) : Bool :=
  !observedHostProperty d.owner d.key && d.owner != IntrinsicName.symbol &&
    intrinsicConstant? d.owner d.key == some d.value

/-- Neither observation changes host state. The binding must keep returning the
same receiver throughout initialization, including across retained units. A
`constant` descriptor premises only the binding read. -/
def Satisfied (d : StableIntrinsic) (w : World) : Prop :=
  w.StableRead (.binding d.binding) (.identity d.owner) ∧
    (d.constant = false → w.StableRead (.property d.owner d.key) d.value)

abbrev Worlds (ds : List StableIntrinsic) (w : World) : Prop :=
  ∀ d ∈ ds, d.Satisfied w

def assumption (d : StableIntrinsic) : String :=
  let result :=
    match d.value with
    | .identity name => s!"the stable host reference {name}"
    | .number bits => s!"the Number with binary64 bits {bits.toNat}"
    | .undef => "undefined"
  if d.constant then
    s!"{d.id}: Throughout initialization, reading the global binding {d.binding} returns the unreplaced intrinsic %{d.owner}% and has no observable effects. (%{d.owner}%.{d.key} is {result} by ECMAScript, which CoreJS models, so it is not a premise.)"
  else
    s!"{d.id}: Throughout initialization, reading the ambient binding {d.binding} returns {d.owner}, and reading its own data property {d.key} returns {result}; both reads have no observable effects."

def readExpr (d : StableIntrinsic) : Expr :=
  .get (.prim (.globalRef d.binding) []) (.str d.key)

/-- The ordinary property evaluator must dispatch this descriptor to the
world's receiver/key observation or to an ECMAScript constant, not to an
intrinsic method. -/
def dispatched (d : StableIntrinsic) : Bool :=
  !((hostNamespaces.lookup d.owner).getD []).contains d.key &&
    (observedHostProperty d.owner d.key || d.constant)

theorem member_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true) (plain : modeledRealmAddr? d.value.val = none) :
    (hostMember d.owner d.key : M w Val) = pure d.value.val := by
  simp only [dispatched, Bool.and_eq_true, Bool.not_eq_true', Bool.or_eq_true] at route
  obtain ⟨notMethod, observed | isConstant⟩ := route
  · have notConstant : d.constant = false := by simp [constant, observed]
    simp only [hostMember, notMethod, observed, Bool.false_eq_true, ↓reduceIte,
      (hw.2 notConstant).readObservedRef_eq_pure plain]
  · have parts := isConstant
    simp only [constant, Bool.and_eq_true, Bool.not_eq_true', bne_iff_ne, ne_eq,
      beq_iff_eq] at parts
    obtain ⟨⟨notObserved, notSymbol⟩, found⟩ := parts
    simp only [hostMember, notMethod, notObserved, beq_iff_eq, notSymbol, found,
      Bool.false_eq_true, ↓reduceIte]

private theorem evalRead_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.owner) = none) (value : modeledRealmAddr? d.value.val = none) (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env d.readExpr = pure d.value.val := by
    have binding := hw.1.readObservedRef_eq_pure owner
    change
      (readObservedRef (.binding d.binding) >>= fun base => getProp (callFn _) base (.str d.key) :
          M w Val) =
        _
    rw [binding, pure_bind]
    change hostMember d.owner d.key = _
    exact member_ok hw route value

private theorem evalRead {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.owner) = none) (value : modeledRealmAddr? d.value.val = none) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = outOfFuel ∨
      evalExpr (W := w) fuel env d.readExpr = pure d.value.val := by
  match fuel with
  | 0 | 1 | 2 => exact Or.inl rfl
  | n + 3 => exact Or.inr (evalRead_ok hw route owner value env n)

private def readMatch (d : StableIntrinsic) : (e : Expr) → Option (PLift (e = d.readExpr))
  | .get (.prim (.globalRef name) []) (.str key) =>
    if h : name = d.binding ∧ key = d.key then
      some
        ⟨by
          rw [h.1, h.2]; rfl⟩
    else none
  | _ => none

/-- `binding.key` for a method `key` of the namespace the world answers for
(`hostNamespaces`), such as `Math.min`: the method's identity. Only the
binding read is premised. -/
def memberExpr (d : StableIntrinsic) (key : String) : Expr :=
  .get (.prim (.globalRef d.binding) []) (.str key)

private theorem evalMember_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w) {key : String}
    (method : ((hostNamespaces.lookup d.owner).getD []).contains key = true)
    (owner : modeledRealmAddr? (.host d.owner) = none) (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env (d.memberExpr key) = pure (.host s!"{d.owner}.{key}") := by
  have binding := hw.1.readObservedRef_eq_pure owner
  change
    (readObservedRef (.binding d.binding) >>= fun base => getProp (callFn _) base (.str key) :
        M w Val) =
      _
  rw [binding, pure_bind]
  change hostMember d.owner key = _
  simp only [hostMember, method, ↓reduceIte]

private def memberMatch (d : StableIntrinsic) :
    (e : Expr) →
      Option ((key : String) ×' (e = d.memberExpr key ∧
        ((hostNamespaces.lookup d.owner).getD []).contains key = true))
  | .get (.prim (.globalRef name) []) (.str text) =>
    if hn : name = d.binding then
      match hk : ((hostNamespaces.lookup d.owner).getD []).find? (fun (k : String) => decide ((k : JSString) = text)) with
      | some key =>
        some ⟨key, by
          have found := List.find?_some hk
          have same : JSString.text key = text := by simpa using found
          rw [memberExpr, hn, ← same],
          List.elem_eq_true_of_mem (List.mem_of_find?_eq_some hk)⟩
      | none => none
    else none
  | _ => none

/-- `binding.key(text)` with one string literal argument: a call of the method the descriptor reads. -/
def registryExpr (d : StableIntrinsic) (text : JSString) : Expr :=
  .callMethod (.prim (.globalRef d.binding) []) (.str d.key) [.str text]

theorem hostCall_symbolFor {w : World} (this : Val) (text : JSString) :
    (hostCall IntrinsicName.symbolFor this [.str text] : M w Val) = pure (.registeredSymbol text) := by
  simp only [hostCall, symbolFor]
  rfl

/-- Through a premised `Symbol.for`, a call with a string literal is the registered symbol for that string, with no
effects: the registry is not state (`Val.registeredSymbol`). -/
private theorem evalRegistry_ok {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.owner) = none) (value : modeledRealmAddr? d.value.val = none)
    (registry : d.value = .identity IntrinsicName.symbolFor) (text : JSString)
    (env : Env) (n : Nat) :
    evalExpr (W := w) (n + 3) env (d.registryExpr text) = pure (.registeredSymbol text) := by
  have binding := hw.1.readObservedRef_eq_pure owner
  change
    (readObservedRef (.binding d.binding) >>= fun base =>
        getProp (callFn (n + 2)) base (.str d.key) >>= fun callee =>
          callFn (n + 2) callee base [.str text] :
        M w Val) =
      _
  rw [binding, pure_bind]
  change
    (hostMember d.owner d.key >>= fun callee => callFn (n + 2) callee (.host d.owner) [.str text] :
        M w Val) =
      _
  rw [member_ok hw route value, pure_bind, registry]
  exact hostCall_symbolFor (.host d.owner) text

private def registryMatch (d : StableIntrinsic) :
    (e : Expr) → Option ((text : JSString) ×' e = d.registryExpr text)
  | .callMethod (.prim (.globalRef name) []) (.str key) [.str text] =>
    if h : name = d.binding ∧ key = d.key then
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
    if h : modeledRealmAddr? (.host d.owner) = none then some (PLift.up h) else none
  if let some ⟨key, eq, method⟩ := d.memberMatch e then
    return ⟨⟨fun w hw fuel env => by
        rw [eq]
        match fuel with
        | 0 | 1 | 2 => exact Or.inl rfl
        | n + 3 => exact Or.inr ⟨_, evalMember_ok hw method owner env n⟩,
      fun w hw fuel env h => by
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 3 := ⟨fuel - 3, by omega⟩
        exact eq ▸ ⟨_, evalMember_ok hw method owner env n⟩⟩⟩
  let ⟨route⟩ ←
    if h : d.dispatched = true then
      some (PLift.up h)
    else
      none
  let ⟨value⟩ ←
    if h : modeledRealmAddr? d.value.val = none then some (PLift.up h) else none
  if registry : d.value = .identity IntrinsicName.symbolFor then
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
    match kind : d.value with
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
