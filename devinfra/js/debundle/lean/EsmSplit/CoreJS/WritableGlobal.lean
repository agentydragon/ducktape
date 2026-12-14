module

public import EsmSplit.CoreJS.ClassParents

public section

namespace CoreJS.WritableGlobal

variable {W : World}

/-- A direct opaque request for the integer-view global record is rejected.
This lemma does not address aliases already present in the input state. -/
theorem privateRecord (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (cells : List (Option Addr)) (args : List WVal) (s : State W) :
    perform call construct code cells (.prim .integerViewGlobals args) s =
      .unknown (.model "global object record requires identifier resolution") s := rfl

/-- The actual lookup emitted for an ambient integer typed-array name. -/
theorem read {s : State W} {o : Obj} {value : Val} (kind : IntegerViewKind) (env : Env) (n : Nat)
    (record : s.objAt integerViewGlobals = some o) (ordinary : o.proxy = none)
    (field : o.props.lookup (.str kind.name) = some (.data value true false true)) :
    evalExpr (n + 3) env (.get (.prim .integerViewGlobals []) (.str kind.name)) s = .ok value s := by
  exact getProp_ownData (callFn (n + 2)) record ordinary field

/-- If the saved cell and the global agree when construction starts, both
expressions pass that value as callee and new target. Argument evaluation
may replace the global, return, or throw with its writes still visible. -/
theorem newBeforeArguments {s : State W} {o : Obj} {value : Val} {cell : Addr}
    (kind : IntegerViewKind) (env : Env) (n : Nat) (saved : Name) (args : List Expr)
    (record : s.objAt integerViewGlobals = some o) (ordinary : o.proxy = none)
    (field : o.props.lookup (.str kind.name) = some (.data value true false true))
    (binding : env.vars.lookup saved = some cell)
    (captured : s.cellAt cell = some ⟨some value, false⟩) :
    let result := (evalArgs (n + 3) env args >>= constructTarget (n + 3) value value) s
    evalExpr (n + 4) env (.new (.get (.prim .integerViewGlobals []) (.str kind.name)) args) s = result ∧
    evalExpr (n + 4) env (.new (.var saved) args) s = result := by
  have lexical : evalExpr (n + 3) env (.var saved) s = .ok value s := by
    change readVar env saved s = _
    simp only [readVar, binding, M.bind_apply, getState, captured]
    rfl
  constructor
  · rw [evalExpr, M.bind_apply, read kind env n record ordinary field]
  · rw [evalExpr, M.bind_apply, lexical]

/-- In the fresh heap a bare read and the prototype's constructor link
resolve to the same object. The name by itself cannot invoke the intrinsic. -/
theorem initial (W : World) (env : Env) (regions n : Nat) (display : Display) (kind : IntegerViewKind) :
    let s := initialState W regions display
    let ctor := integerViewConstructor kind
    evalExpr (n + 3) env (.get (.prim .integerViewGlobals []) (.str kind.name)) s = .ok (.obj ctor) s ∧
    getProp (callFn n) (.obj (integerViewProto kind)) (.str "constructor") s = .ok (.obj ctor) s ∧
    (s.objAt ctor).bind Obj.code = some (.host kind.identity.handle) ∧
    IntegerViewKind.ofHostHandle? kind.identity.handle = some kind ∧
    IntegerViewKind.ofHostHandle? kind.name = none := by
  have heap : (initialState W regions display).heap[0]? = some builtins := by
    simp [initialState, Array.getElem?_append]
  have atSlot (a : Addr) (root : a.region = 0) (hand : a.index < handWritten.size := by
        rw [handWritten_size]; first | decide | cases kind <;> decide) :
      (initialState W regions display).objAt a = handWritten[a.index]? := by
    simp [State.objAt, root, heap, builtins_getElem?_handWritten hand]
  have record : (initialState W regions display).objAt integerViewGlobals = some integerViewGlobalObject := by
    rw [atSlot _ rfl]
    rfl
  have proto : (initialState W regions display).objAt (integerViewProto kind) =
      some (integerViewPrototypeObject kind) := by
    rw [atSlot _ rfl]
    cases kind <;> rfl
  refine ⟨read kind env n record rfl ?_, getProp_ownData (callFn n) proto rfl
    (w := true) (e := false) (c := true) ?_, ?_, ?_, ?_⟩
  · cases kind <;> rfl
  · rfl
  · rw [atSlot _ rfl]
    cases kind <;> rfl
  · cases kind <;> rfl
  · cases kind <;> rfl

/-- For every pair of modeled constructors, strict equality of the initial
global reads and equality of the native dispatch handles both coincide with
kind equality. In particular, sharing an element width cannot merge them. -/
theorem initialIdentity (W : World) (env : Env) (regions n : Nat) (display : Display)
    (left right : IntegerViewKind) :
    let s := initialState W regions display
    evalExpr (n + 4) env (.binary .strictEq
      (.get (.prim .integerViewGlobals []) (.str left.name))
      (.get (.prim .integerViewGlobals []) (.str right.name))) s =
        .ok (.bool (left == right)) s ∧
    (left.identity.handle = right.identity.handle ↔ left = right) := by
  obtain ⟨readLeft, _, _, handleLeft, _⟩ := initial W env regions n display left
  obtain ⟨readRight, _, _, handleRight, _⟩ := initial W env regions n display right
  constructor
  · rw [evalExpr, M.bind_apply, readLeft]
    simp only [M.bind_apply, readRight]
    cases left <;> cases right <;> rfl
  · refine ⟨fun eq => ?_, congrArg (fun k : IntegerViewKind => k.identity.handle)⟩
    rw [eq, handleRight] at handleLeft
    exact Option.some.inj handleLeft.symm

private def replace (key : String) (value : Val) (o : Obj) : Obj :=
  {o with props := setOwn o.props (.str key) (.data value true false true)}

private theorem lookupField {s : State W} {o : Obj} {old : Val} (key : String)
    (record : s.objAt integerViewGlobals = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data old true false true)) :
    lookupProp integerViewGlobals (.str key) s = .ok (some (.data old true false true)) s := by
  have enough := State.objectCount_pos_of_objAt record
  cases count : s.objectCount with
  | zero => simp [count] at enough
  | succ n => simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep,
      count, findOnPrototype, proxyLookupStep, plain, findProp, record, propertyAt, field]

/-- For a present binding the lowering agrees with CoreJS's resolved global
object reference. No complete snapshot is assumed for other names. For
PutValue, this condition is checked in the state after the RHS. -/
theorem objectReference {s : State W} {o : Obj} {old : Val}
    (kind : IntegerViewKind) (env : Env) (n : Nat) (v : Val)
    (record : s.objAt integerViewGlobals = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str kind.name) = some (.data old true false true)) :
    readGlobal (callFn (n + 2)) kind.name (.object integerViewGlobals) s =
      evalExpr (n + 3) env (.get (.prim .integerViewGlobals []) (.str kind.name)) s ∧
    writeGlobal (callFn (n + 2)) kind.name (.object integerViewGlobals) v s =
      setProp (callFn (n + 2)) (.obj integerViewGlobals) (.str kind.name) v s := by
  have found := lookupField kind.name record plain field
  constructor
  · rw [readGlobal, M.bind_apply, found]
    rfl
  · rw [writeGlobal, M.bind_apply, found]
    rfl

/-- Assignment to an existing ordinary writable global keeps the descriptor
flags and uses the usual write guard. -/
private theorem store {s : State W} {o : Obj} {old : Val} (key : String) (v : Val) (call : Call W)
    (record : s.objAt integerViewGlobals = some o) (plain : o.proxy = none)
    (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str key) = some (.data old true false true)) :
    setProp call (.obj integerViewGlobals) (.str key) v s =
      writeObj integerViewGlobals (replace key v) s := by
  have lookup := lookupField key record plain field
  have inspect : inspectProxyLookup integerViewGlobals (.str key) s = .ok none s := by
    cases found : proxyLookup s integerViewGlobals (.str key) with
    | none => simp [inspectProxyLookup, found]
    | some proxy => simp [lookupProp, found, unknown] at lookup
  have direct : inspectProxy (.obj integerViewGlobals) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj integerViewGlobals s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl,
    direct, get, noView]
  rw [setFromWith, setFromWithFuel.eq_1, setFromWithOutcomeFuel.eq_1]
  simp only [M.bind_apply, inspect, direct, ordinarySetOutcome, lookup, setOnReceiverOutcome,
    get, field, defineOwn, ordinary, ownIndexWrite, noView,
    Option.isSome_none, Option.isNone_some, Option.getD_some, Bool.and_false, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte]
  change ((writeObj integerViewGlobals (replace key v) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = _
  simp only [M.bind_apply]
  cases writeObj integerViewGlobals (replace key v) s <;> rfl

private theorem lookup_setOwn (props : List (PropertyKey × Property)) (key : PropertyKey) (p : Property) :
    (setOwn props key p).lookup key = some p := by
  induction props with
  | nil => simp [setOwn]
  | cons row rest ih =>
    obtain ⟨k, x⟩ := row
    by_cases same : k = key
    · subst k; simp [setOwn]
    have miss : (k == key) = false := by simpa using same
    have back : (key == k) = false := by simpa using Ne.symm same
    have step : setOwn ((k, x) :: rest) key p = (k, x) :: setOwn rest key p := by
      simp only [setOwn, List.any_cons, miss, Bool.false_or]
      split <;> simp [same]
    rw [step]
    simpa [List.lookup, back] using ih

/-- The RHS may reenter the evaluator. Check the record in the resulting state,
allowing earlier replacements. The store leaves every lexical cell (including
saved references) and every other object (including the constructor) intact. -/
theorem overwrite {s mid : State W} {o : Obj} {old v : Val}
    (kind : IntegerViewKind) (env : Env) (n : Nat) (rhs : Expr)
    (evaluated : evalExpr (n + 3) env rhs s = .ok v mid)
    (record : mid.objAt integerViewGlobals = some o)
    (plain : o.proxy = none) (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str kind.name) = some (.data old true false true))
    (unsealed : W.sealedBy integerViewGlobals = none) :
    ∃ t, evalExpr (n + 4) env
        (.assign (.member (.prim .integerViewGlobals []) (.str kind.name)) rhs) s = .ok v t ∧
      evalExpr (n + 3) env (.get (.prim .integerViewGlobals []) (.str kind.name)) t = .ok v t ∧
      t.cells = mid.cells ∧
      ∀ a, a ≠ integerViewGlobals → t.objAt a = mid.objAt a := by
  let f := Obj.withWrite (replace kind.name v)
  let t := {mid with heap := mid.heap.modify integerViewGlobals.region (·.modify integerViewGlobals.index f)}
  have write : modifyObj integerViewGlobals f mid = .ok () t := rfl
  have put : setProp (callFn (n + 3)) (.obj integerViewGlobals) (.str kind.name) v mid = .ok () t := by
    rw [store _ _ _ record plain ordinary noView field]
    have ne : integerViewGlobals ≠ objectProto := by decide
    simp [writeObj, unsealed, State.rootWriteViolation, ne, modifyObj, t, f]
  refine ⟨t, ?_, read kind env n (modifyObj_self record write) (by simp [f, replace, plain]) ?_,
    rfl, objAt_modify _ _ _⟩
  · change (evalExpr (n + 3) env rhs >>= fun value =>
      setProp (callFn (n + 3)) (.obj integerViewGlobals) (.str kind.name) value >>= fun _ => pure value) s = _
    rw [M.bind_apply, evaluated]
    simp only [M.bind_apply, put]
    rfl
  · simp [f, replace, lookup_setOwn]

/-- After assigning an object, the source expression `saved === Uint8Array`
compares the saved constructor's address with the actual RHS address. This
covers both replacement and restoring the same constructor. -/
theorem savedComparison {s mid : State W} {o : Obj} {old : Val} {replacement cell : Addr}
    (kind : IntegerViewKind) (env : Env) (n : Nat) (rhs : Expr) (saved : Name)
    (evaluated : evalExpr (n + 3) env rhs s = .ok (.obj replacement) mid)
    (binding : env.vars.lookup saved = some cell)
    (captured : mid.cellAt cell = some ⟨some (.obj (integerViewConstructor kind)), false⟩)
    (record : mid.objAt integerViewGlobals = some o)
    (plain : o.proxy = none) (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str kind.name) = some (.data old true false true))
    (unsealed : W.sealedBy integerViewGlobals = none) :
    ∃ t, evalExpr (n + 4) env
        (.assign (.member (.prim .integerViewGlobals []) (.str kind.name)) rhs) s = .ok (.obj replacement) t ∧
      evalExpr (n + 4) env (.binary .strictEq (.var saved)
        (.get (.prim .integerViewGlobals []) (.str kind.name))) t =
          .ok (.bool (integerViewConstructor kind == replacement)) t := by
  obtain ⟨t, assigned, fresh, cells, _⟩ :=
    overwrite kind env n rhs evaluated record plain ordinary noView field unsealed
  have kept : t.cellAt cell = mid.cellAt cell := by simp only [State.cellAt, cells]
  have lexical : evalExpr (n + 3) env (.var saved) t = .ok (.obj (integerViewConstructor kind)) t := by
    change readVar env saved t = _
    simp only [readVar, binding, M.bind_apply, getState, kept, captured]
    rfl
  refine ⟨t, assigned, ?_⟩
  rw [evalExpr, M.bind_apply, lexical]
  simp only [M.bind_apply, fresh]
  rfl

end CoreJS.WritableGlobal

end
