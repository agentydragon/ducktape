module

public import EsmSplit.CoreJS.OwnDataRead

@[expose] public section

namespace CoreJS

private theorem lookup_map_replace {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property),
      (props.map fun (q : PropertyKey × Property) =>
          if q.1 == k then (q.1, p) else (q.1, q.2)).lookup k' = props.lookup k'
  | [] => rfl
  | (k0, p0) :: qs => by
    have rest := lookup_map_replace (p := p) h qs
    by_cases h0 : k0 = k
    · subst h0
      have hk' : (k' == k0) = false := by simpa using h
      simp only [List.map_cons, beq_self_eq_true, ↓reduceIte, List.lookup, hk']
      exact rest
    · have hb : (k0 == k) = false := by simpa using h0
      simp only [List.map_cons, hb, Bool.false_eq_true, ↓reduceIte, List.lookup]
      split
      · rfl
      · exact rest

private theorem lookup_append_ne {k k' : PropertyKey} {p : Property} (h : k' ≠ k) :
    ∀ props : List (PropertyKey × Property), (props ++ [(k, p)]).lookup k' = props.lookup k'
  | [] => by simp [List.lookup, show (k' == k) = false by simpa using h]
  | (k0, p0) :: qs => by
    simp only [List.cons_append, List.lookup]
    split
    · rfl
    · exact lookup_append_ne (p := p) h qs

theorem lookup_setOwn_ne {props : List (PropertyKey × Property)} {k k' : PropertyKey}
    {p : Property} (h : k' ≠ k) : (setOwn props k p).lookup k' = props.lookup k' := by
  unfold setOwn
  split
  · exact lookup_map_replace h props
  · exact lookup_append_ne h props

/-- The whole-state effect of installing an ordinary own data field. -/
def State.withOwnData (s : State W) (receiver : Addr) (key : String) (v : Val) : State W :=
  { s with heap := s.heap.modify receiver.region (·.modify receiver.index
    (Obj.withWrite fun obj => { obj with props := setOwn obj.props (.str key) (.data v true true true) })) }

def State.rootAllowsOwnData (s : State W) (receiver : Addr) (key : String) (v : Val) : Prop :=
  s.rootWriteViolation receiver
    (fun obj => { obj with props := setOwn obj.props (.str key) (.data v true true true) }) = none

/-- The assignment branch of a public-field helper, once the actual `in` test
has returned false. The absent key must also permit ordinary property creation. An out-of-bounds
integer index on an inherited typed array is absent but suppresses creation. The result
names its exact heap update, including the enumeration revision, and preserves
every other component of the state. No setter or host function runs. -/
theorem setProp_after_absent {s : State W} {receiver : Addr} {o : Obj} {key : String}
    (present : s.objAt receiver = some o) (ordinary : o.array = false) (noView : o.integerView = none) (extensible : o.extensible = true)
    (unsealed : W.sealedBy receiver = none)
    (absent : hasProp (.str key) (.obj receiver) s = .ok (.bool false) s)
    (ordinaryMiss : missingIntegerIndexOwner s receiver (.str key) = none)
    (call : Call W) (v : Val) (allows : s.rootAllowsOwnData receiver key v) :
    setProp call (.obj receiver) (.str key) v s =
      .ok () (s.withOwnData receiver key v) := by
  have lookup : lookupProp receiver (.str key) s = .ok none s := by
    simp only [hasProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl] at absent
    cases found : lookupProp receiver (.str key) s with
    | ok value state =>
      cases value
      · have same : state = s := by simpa [found, pure] using absent
        subst state
        rfl
      · simp [found, pure] at absent
    | throw | unknown | fuel | violated => simp [found] at absent
  have plain : o.proxy = none := by
    have enough := State.objectCount_pos_of_objAt present
    cases count : s.objectCount with
    | zero => simp [count] at enough
    | succ n =>
      cases found : o.proxy with
      | none => rfl
      | some proxy => simp [lookupProp, proxyLookup, count, findOnPrototype, present, proxyLookupStep, found, unknown] at lookup
  have own : o.props.lookup (.str key) = none := by
    have enough := State.objectCount_pos_of_objAt present
    cases count : s.objectCount with
    | zero => simp [count] at enough
    | succ n =>
      cases field : o.props.lookup (.str key) with
      | none => rfl
      | some p =>
        cases p <;> simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep, count,
          findOnPrototype, present, proxyLookupStep, plain, findProp, propertyAt, field, unknown] at lookup
  have get : getNonProxyObj receiver s = .ok o s := by simp [getNonProxyObj, present, plain]
  have noProxyLookup : proxyLookup s receiver (.str key) = none := by
    cases found : proxyLookup s receiver (.str key) with
    | none => rfl
    | some proxy =>
      simp only [lookupProp, found] at lookup
      cases lookup
  have inspectLookup : inspectProxyLookup receiver (.str key) s = .ok none s := by
    simp [inspectProxyLookup, noProxyLookup]
  have inspectReceiver : inspectProxy (.obj receiver) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, present, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl]
  have dispatch : setFromWith call receiver (.obj receiver) (.str key) v s =
      setFrom call receiver (.obj receiver) (.str key) v s := by
    change setFromWithFuel proxySetDispatchLimit call receiver (.obj receiver) (.str key) v s = _
    rw [setFromWithFuel.eq_1]
    rw [setFromWithOutcomeFuel.eq_1]
    simp only [M.bind_apply, inspectLookup, inspectReceiver, setFrom]
  have writes : writeObj receiver (fun obj => { obj with props := setOwn obj.props (.str key) (.data v true true true) }) s =
      .ok () (s.withOwnData receiver key v) := by
    simp only [State.rootAllowsOwnData] at allows
    simp [writeObj, unsealed, allows, State.withOwnData, modifyObj]
  simp only [inspectReceiver, M.bind_apply, get, noView]
  rw [dispatch]
  simp only [setFrom, ordinarySetOutcome, setOnReceiverOutcome, M.bind_apply, lookup,
    inspectMissingIntegerIndex, ordinaryMiss, get, own, ordinarySetWithOwnDescriptorReceiver,
    defineOwnForSet, defineOwnWith, extensible, Bool.not_true, ordinary, noView,
    Option.isSome_none, Bool.false_and, Bool.false_eq_true, ↓reduceIte, ownIndexWrite,
    Option.isNone_some, Option.getD_some]
  change ((writeObj receiver (fun obj =>
    { obj with props := setOwn obj.props (.str key) (.data v true true true) }) >>=
    fun _ => pure SetOutcome.applied) >>= SetOutcome.requireSuccess) s = _
  rw [M.bind_apply, M.bind_apply, writes]
  rfl

end CoreJS

end
