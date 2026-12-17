module

public import EsmSplit.CoreJS.Runtime.Object.Access

public section

namespace CoreJS

variable {W : World}

/-- The host observation and the live descriptor chain behind an answer.
An absent result excludes even accessors returning undefined at all three
levels. No descriptor value is needed for a present result. -/
@[expose] def FunctionTagResult (s : State W) (name : String) (present : Bool) : Prop :=
  ∃ host own fn root, W.hostObject name = some host ∧ host.identity = name ∧
    host.htmlDda = false ∧ intrinsicType? name = some .function ∧ host.ownFunctionTag = some own ∧
    s.objAt functionProto = some fn ∧ fn.proxy = none ∧ fn.proto = some objectProto ∧
    s.objAt objectProto = some root ∧ root.proxy = none ∧ root.proto = none ∧
    (present = false ↔ own = false ∧ fn.props.lookup (.symbol (.wellKnown .toStringTag)) = none ∧
      root.props.lookup (.symbol (.wellKnown .toStringTag)) = none)

theorem functionTag?_evidence {s : State W} {name : String} {present : Bool}
    (found : functionTag? s name = some present) : FunctionTagResult s name present := by
  have passed {p : Prop} [Decidable p] {u : Unit} (ok : (guard p : Option Unit) = some u) : p := by
    by_cases no : p
    · exact no
    simp [guard, no, show (failure : Option Unit) = none from rfl] at ok
  unfold functionTag? at found
  obtain ⟨host, hhost, found⟩ := Option.bind_eq_some_iff.mp found
  obtain ⟨_, hid, found⟩ := Option.bind_eq_some_iff.mp found
  obtain ⟨own, hown, found⟩ := Option.bind_eq_some_iff.mp found
  obtain ⟨fn, hfn, found⟩ := Option.bind_eq_some_iff.mp found
  obtain ⟨root, hroot, found⟩ := Option.bind_eq_some_iff.mp found
  obtain ⟨_, hchain, result⟩ := Option.bind_eq_some_iff.mp found
  have identity := passed hid
  have chain := passed hchain
  simp only [Bool.and_eq_true, beq_iff_eq, Bool.not_eq_true', Option.isNone_iff_eq_none] at identity chain
  refine ⟨host, own, fn, root, hhost, identity.1.1, identity.1.2, identity.2, hown,
    hfn, chain.1.1.1, chain.1.1.2, hroot, chain.1.2, chain.2, ?_⟩
  rw [← Option.some.inj result]
  simp [and_assoc]

theorem weakMapTag?_evidence {s : State W} {name : String} {present : Bool}
    (found : weakMapTag? s name = some present) :
    name = CollectionKind.weakMap.identity ∧ FunctionTagResult s name present := by
  unfold weakMapTag? at found
  split at found
  · next same => exact ⟨beq_iff_eq.mp same, functionTag?_evidence found⟩
  · contradiction

/-- The actual in-operator only accepts the observed tag. The whole state
is unchanged, including when an inherited descriptor has a getter. -/
theorem hasProp_host_symbol {s t : State W} {name : String} {key : SymbolId} {v : Val}
    (ok : hasProp (.symbol key) (.host name) s = .ok v t) :
    key = .wellKnown .toStringTag ∧ t = s ∧ ∃ found, v = .bool found ∧ FunctionTagResult s name found := by
  cases keyable : key.keyable
  · simp [hasProp, toKey, keyable, lift, bind, unknown] at ok
  change (do match ← toKey (.symbol key) with
    | .str k => observeHostIn name k
    | k => hasHostSymbol name k : M W Val) s = .ok v t at ok
  simp only [toKey, keyable, ite_true] at ok
  change hasHostSymbol name (.symbol key) s = .ok v t at ok
  by_cases same : key = .wellKnown .toStringTag
  · subst key
    cases result : functionTag? s name with
    | none => simp [hasHostSymbol, result] at ok
    | some present =>
      simp [hasHostSymbol, result] at ok
      exact ⟨rfl, ok.2.symm, present, ok.1.symm, functionTag?_evidence result⟩
  · simp [hasHostSymbol, same] at ok

/-- A negative presence check justifies the actual inherited read at
the same state. Starting on Function.prototype with the observed callable
as receiver returns undefined without invoking a getter or changing state. -/
theorem FunctionTagResult.absent_getFrom {s : State W} {name : String} (call : Call W)
    (absent : FunctionTagResult s name false) :
    getFrom call functionProto (.host name) (.symbol (.wellKnown .toStringTag)) s = .ok .undef s := by
  obtain ⟨_, _, fn, root, _, _, _, _, _, f, plain, parent, r, ordinary, last, missing⟩ := absent
  obtain ⟨_, noFn, noRoot⟩ := missing.mp rfl
  let key := PropertyKey.symbol (.wellKnown .toStringTag)
  have noSlot (o : Obj) (h : o.props.lookup key = none) : propertyAt s o key = none := by
    unfold propertyAt
    rw [h]
    cases o.integerView <;> rfl
  have skip := noSlot fn noFn
  have finish := noSlot root noRoot
  have walk : proxyLookup s functionProto key = none ∧
      hostConstructorLookup s functionProto key = false ∧
      findProp s s.objectCount functionProto key = .known none := by
    have distinct : objectProto ≠ functionProto := by decide
    unfold proxyLookup hostConstructorLookup findProp
    match s.objectCount with
    | 0 => exact ⟨rfl, rfl, rfl⟩
    | 1 | _ + 2 =>
      simp [findOnPrototype, proxyLookupStep, hostConstructorLookupStep, f, plain, skip,
        parent, r, ordinary, finish, last, distinct]
  obtain ⟨noProxy, noHost, notFound⟩ := walk
  have lookup : lookupProp functionProto key s = .ok none s := by
    simp only [lookupProp, noProxy, noHost, Bool.false_eq_true, ↓reduceIte, notFound]
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, lookup]
  rfl

theorem weakMapTag?_absent_getFrom {s : State W} {name : String} (call : Call W)
    (absent : weakMapTag? s name = some false) :
    getFrom call functionProto (.host name) (.symbol (.wellKnown .toStringTag)) s = .ok .undef s :=
  (weakMapTag?_evidence absent).2.absent_getFrom call

/-- A fact about the inherited lookup never licenses a direct read on a
host value. This remains a separate operation at the evaluator boundary. -/
theorem getProp_host_tag (s : State W) (name : String) (call : Call W) :
    getProp call (.host name) (.symbol (.wellKnown .toStringTag)) s =
      .unknown (.model s!"a symbol property of host value {name}") s := rfl

end CoreJS

end
