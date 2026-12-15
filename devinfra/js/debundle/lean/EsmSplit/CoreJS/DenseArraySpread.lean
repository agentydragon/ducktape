module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype

@[expose] public section

/-! Exact fuel and effects of spreading a dense array through the native
iterator. These checks only read descriptors. The evaluator still uses the
full iterator protocol. -/

namespace CoreJS

variable {W : World}

abbrev arrayIteratorKey : PropertyKey := .symbol (.wellKnown .iterator)

/-- The two own data descriptors needed to acquire a native Array cursor. -/
def NativeArrayIteration (s : State W) : Prop :=
  (∃ o, s.objAt arrayProto = some o ∧ o.proxy = none ∧
    o.props.lookup arrayIteratorKey = some (.data (.host "Array.prototype.values") true false true)) ∧
  (∃ o, s.objAt arrayIteratorProto = some o ∧ o.proxy = none ∧
    o.props.lookup (.str "next") = some (.data arrayIteratorNextValue true false true))

theorem NativeArrayIteration.extend {s t : State W} (h : NativeArrayIteration s)
    (keep : ∀ a o, s.objAt a = some o → t.objAt a = some o) : NativeArrayIteration t := by
  obtain ⟨⟨p, hp, ordinaryP, hm⟩, ⟨q, hq, ordinaryQ, hn⟩⟩ := h
  exact ⟨⟨p, keep _ _ hp, ordinaryP, hm⟩, ⟨q, keep _ _ hq, ordinaryQ, hn⟩⟩

/-- Prototype access can update internal bookkeeping. Only the own
descriptors determine whether array iteration is native. -/
theorem NativeArrayIteration.ofProps {s t : State W} (h : NativeArrayIteration s)
    (iterator : (t.objAt arrayProto).map Obj.propertySnapshot = (s.objAt arrayProto).map Obj.propertySnapshot)
    (next : (t.objAt arrayIteratorProto).map Obj.propertySnapshot = (s.objAt arrayIteratorProto).map Obj.propertySnapshot) :
    NativeArrayIteration t := by
  have transport (a : Addr) (key : PropertyKey) (p : Property)
      (equal : (t.objAt a).map Obj.propertySnapshot = (s.objAt a).map Obj.propertySnapshot)
      (source : ∃ o, s.objAt a = some o ∧ o.proxy = none ∧ o.props.lookup key = some p) :
      ∃ o, t.objAt a = some o ∧ o.proxy = none ∧ o.props.lookup key = some p := by
    obtain ⟨o, record, ordinary, found⟩ := source
    rw [record] at equal
    obtain ⟨target, atObj, props⟩ := Option.map_eq_some_iff.mp equal
    have views := Prod.mk.inj props
    exact ⟨target, atObj, views.1.trans ordinary, by rw [views.2, found]⟩
  exact ⟨transport _ _ _ iterator h.1, transport _ _ _ next h.2⟩

def nativeArrayIteration? (s : State W) : Option (PLift (NativeArrayIteration s)) :=
  match hp : s.objAt arrayProto, hq : s.objAt arrayIteratorProto with
  | some p, some q =>
    match hm : p.props.lookup arrayIteratorKey, hn : q.props.lookup (.str "next") with
    | some (.data (.host "Array.prototype.values") true false true),
        some (.data (.obj next) true false true) =>
      if hNext : next = arrayIteratorNextAddr then
        if ordinary : p.proxy = none ∧ q.proxy = none then
          some ⟨⟨⟨p, hp, ordinary.1, hm⟩,
            ⟨q, hq, ordinary.2, by simpa [arrayIteratorNextValue, hNext] using hn⟩⟩⟩
        else none
      else none
    | _, _ => none
  | _, _ => none

private theorem index_lt_objectCount {s : State W} {a : Addr} {o : Obj}
    (hObj : s.objAt a = some o) : a.index < s.objectCount := by
  unfold State.objAt at hObj
  obtain ⟨region, hRegion, hLookup⟩ := Option.bind_eq_some_iff.mp hObj
  have hIndex := (Array.getElem?_eq_some_iff.mp hLookup).1
  rw [State.objectCount, ← Array.foldl_toList, ← List.foldl_map (f := Array.size) (g := (· + ·)), ←
    List.sum_eq_foldl]
  have leSum : ∀ xs : List Nat, region.size ∈ xs → region.size ≤ xs.sum := by
    intro xs hm
    induction xs with
    | nil => contradiction
    | cons x xs ih =>
      simp only [List.mem_cons, List.sum_cons] at hm ⊢
      rcases hm with hx | hxs
      · omega
      · have := ih hxs
        omega
  exact Nat.lt_of_lt_of_le hIndex (leSum _ (List.mem_map_of_mem (f := Array.size)
    (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hRegion))))

private theorem getIterator_native {s : State W} {a : Addr} {o : Obj}
    (source : s.objAt a = some o) (ordinary : o.proxy = none) (parent : o.proto = some arrayProto)
    (own : o.props.lookup arrayIteratorKey = none) (native : NativeArrayIteration s)
    (call : Call W) : getIterator call (.obj a) s = .ok (.array a 0) s := by
  obtain ⟨⟨p, hp, ordinaryP, hm⟩, ⟨q, hq, ordinaryQ, hn⟩⟩ := native
  have found : lookupProp a arrayIteratorKey s =
      .ok (some (.data (.host "Array.prototype.values") true false true)) s := by
    unfold lookupProp
    have counted := index_lt_objectCount hq
    have index : 1 ≤ arrayIteratorProto.index := by decide
    obtain ⟨n, count⟩ : ∃ n, s.objectCount = n + 2 := ⟨s.objectCount - 2, by omega⟩
    have different : arrayProto ≠ functionProto := by decide
    cases h : o.integerView <;>
      simp [count, findProp, proxyLookup, proxyLookupStep, hostConstructorLookup, hostConstructorLookupStep,
        different, findOnPrototype, ordinary, ordinaryP,
        propertyAt, source, own, parent, hp, hm, h, integerIndex, arrayIteratorKey, PropertyKey.string?]
  have method : getProp call (.obj a) (.symbol (.wellKnown .iterator)) s =
      .ok (.host "Array.prototype.values") s := by
    change getFrom call a (.obj a) arrayIteratorKey s = _
    have noProxy : proxyLookup s a arrayIteratorKey = none := by
      cases hit : proxyLookup s a arrayIteratorKey with
      | none => rfl
      | some proxy => simp [lookupProp, hit, unknown] at found
    rw [getFrom_of_noProxy call _ noProxy]
    simp only [getOrdinaryFromWith, M.bind_apply, found]
    rfl
  have next : checkArrayIteratorNext s = .ok () s := by
    simp only [checkArrayIteratorNext, M.bind_apply, getNonProxyObj, hq, ordinaryQ, Option.isSome_none, Bool.false_eq_true, ↓reduceIte, hn]
    rfl
  simp only [getIterator, M.bind_apply, method, requireIteratorObject]
  have addrResult : (pure a : M W Addr) s = .ok a s := rfl
  simp only [addrResult, next]
  rfl

def inRange (length : Float) (index : Nat) : Prop :=
  index < 9007199254740991 ∧ Float.ofNat (index + 1) ≤ length

/-- Own data on every visited index and an exact last cursor position. -/
def DenseSteps (o : Obj) (length : Float) : Nat → List Val → Prop
  | i, [] => ¬ inRange length i
  | i, v :: rest => inRange length i ∧
    (∃ w e c, o.props.lookup (.str (toString i)) = some (.data v w e c)) ∧
    DenseSteps o length (i + 1) rest

def steps? (o : Obj) (length : Float) : (index left : Nat) →
    Option ((texts : List JSString) ×' DenseSteps o length index (texts.map Val.str))
  | i, 0 =>
    if h : i < 9007199254740991 ∧ Float.ofNat (i + 1) ≤ length then none
    else some ⟨[], h⟩
  | i, left + 1 => do
    if h : i < 9007199254740991 ∧ Float.ofNat (i + 1) ≤ length then
      match item : o.props.lookup (.str (toString i)) with
      | some (.data (.str text) w e c) =>
        let ⟨rest, hs⟩ ← steps? o length (i + 1) left
        some ⟨text :: rest, h, ⟨w, e, c, item⟩, hs⟩
      | _ => none
    else none

/-- The values obtained by iterating an exact array record, in index order. -/
structure DenseStringSnapshot (o : Obj) where
  texts : List JSString
  ordinary : o.proxy = none
  parent : o.proto = some arrayProto
  absent : o.props.lookup arrayIteratorKey = none
  length : Float
  size : o.props.lookup (.str "length") = some (.data (.num length) true false false)
  dense : DenseSteps o length 0 (texts.map Val.str)

def denseStringSnapshot? (o : Obj) : Option (DenseStringSnapshot o) := do
  let indices ← (denseArrayIndices 4096 "expected a small dense array of strings" o).toOption
  if witness : o.proxy = none ∧ o.proto = some arrayProto then
    match absent : o.props.lookup arrayIteratorKey, size : o.props.lookup (.str "length") with
    | none, some (.data (.num length) true false false) =>
      let ⟨texts, checked⟩ ← steps? o length 0 indices.length
      some ⟨texts, witness.1, witness.2, absent, length, size, checked⟩
    | _, _ => none
  else none

private theorem collect_dense {s : State W} {a : Addr} {o : Obj} {length : Float}
    (source : s.objAt a = some o) (ordinary : o.proxy = none) (size : o.props.lookup (.str "length") = some (.data (.num length) true false false))
    (call : Call W) (i : Nat) (values : List Val) (dense : DenseSteps o length i values) (fuel : Nat) :
    collectIterator call fuel (.array a i) s =
      if values.length < fuel then .ok values s else .fuel := by
  induction values generalizing i fuel with
  | nil =>
    cases fuel with
    | zero => rfl
    | succ fuel =>
      have exhausted : ¬ (i < 9007199254740991 ∧ Float.ofNat (i + 1) ≤ length) := dense
      have done :
          (!(decide (i < 9007199254740991) && decide (Float.ofNat (i + 1) ≤ length))) = true := by
        rw [Bool.not_eq_true']
        exact Bool.eq_false_iff.mpr (fun h => exhausted (by simpa only [Bool.and_eq_true, decide_eq_true_eq] using h))
      simp only [collectIterator, iteratorStep, M.bind_apply, getProp_ownData call source ordinary size, done,
        ↓reduceIte, List.length_nil, Nat.zero_lt_succ]
      rfl
  | cons v rest ih =>
    cases fuel with
    | zero => rfl
    | succ fuel =>
      obtain ⟨valid, ⟨w, e, c, item⟩, tail⟩ := dense
      have inside :
          (!(decide (i < 9007199254740991) && decide (Float.ofNat (i + 1) ≤ length))) = false := by
        simpa only [Bool.not_eq_false', Bool.and_eq_true, decide_eq_true_eq, inRange] using valid
      simp only [collectIterator, iteratorStep, M.bind_apply, getProp_ownData call source ordinary size,
        inside, Bool.false_eq_true, ↓reduceIte, getProp_ownData call source ordinary item]
      change ((collectIterator call fuel (.array a (i + 1))) >>= fun vs => pure (v :: vs)) s = _
      rw [M.bind_apply, ih (i + 1) tail fuel]
      simp only [List.length_cons, Nat.add_lt_add_iff_right]
      by_cases enough : rest.length < fuel <;> simp [enough] <;> rfl

theorem DenseStringSnapshot.iterate {s : State W} {a : Addr} {o : Obj} (checked : DenseStringSnapshot o)
    (atObj : s.objAt a = some o) (native : NativeArrayIteration s) (call : Call W) (fuel : Nat) :
    iteratorValues fuel call (.obj a) s =
      if checked.texts.length < fuel then .ok (checked.texts.map Val.str) s else .fuel := by
  simp only [iteratorValues, M.bind_apply, getIterator_native atObj checked.ordinary checked.parent checked.absent native call]
  simpa only [List.length_map] using collect_dense atObj checked.ordinary checked.size call 0 _ checked.dense fuel

end CoreJS

end
