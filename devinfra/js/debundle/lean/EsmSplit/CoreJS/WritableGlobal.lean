module

public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.OwnDataRead
public import EsmSplit.CoreJS.Host.HostProfile
public import EsmSplit.CoreJS.Runtime.GlobalReference
public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.HeapMap

public section

namespace CoreJS.WritableGlobal

open Machine

variable {W : World}

/-- A raw request cannot hand the ordinary global object record to the host. -/
theorem notWorldRequest (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (cells : List (Option Addr)) (args : List WVal) (s : State W) :
    perform call construct code cells (.prim .globalObject args) s =
      .unknown (.model "global object record requires identifier resolution") s := rfl

/-- [GetValue](https://tc39.es/ecma262/#sec-getvalue) for a writable
global. The current field can already hold a replacement. -/
theorem read {s : State W} {o : Obj} {value : Val} (key : String) (env : Env)
    (record : s.objAt globalObject = some o) (ordinary : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data value true false true)) :
    Evaluates s env (.get (.prim .globalObject []) (.str key)) 7 value s :=
  Evaluates.member (i := 3) (x := .obj globalObject) (t := s) (fun _ _ => rfl)
    (fun _ => getProp_ownData _ record ordinary field)

theorem savedValue {s : State W} {value : Val} {cell : Addr} {env : Env} {saved : Name}
    (binding : env.vars.lookup saved = some cell)
    (captured : s.cellAt cell = some ⟨some value, false⟩) :
    Evaluates s env (.var saved) 1 value s := by
  apply Evaluates.named
  simp only [readVar, binding, M.bind_apply, getState, captured]
  rfl

/-- A saved alias and the live global have different lookup costs. If
they agree at the call site, each leaves exactly the same fuel and frames
for the arguments. Both forms keep writes, throws and suspension during
argument evaluation. -/
theorem beforeArguments {s : State W} {o : Obj} {v : Val} {key : String} {saved : Name} {env : Env}
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data v true false true))
    (alias : readVar env saved s = .ok v s)
    (es : List Expr) (k : List Frame) (n : Nat) :
    let live := Expr.get (.prim .globalObject []) (.str key)
    run (n+9) (.expr env (.call live es), k) s =
      run (n+3) (.expr env (.call (.var saved) es), k) s ∧
    run (n+9) (.expr env (.new live es), k) s =
      run (n+3) (.expr env (.new (.var saved) es), k) s := by
  have current := (read key env record plain field).beforeArguments es k n
  have captured := (Evaluates.named alias).beforeArguments es k n
  exact ⟨current.1.trans captured.1.symm, current.2.trans captured.2.symm⟩

/-- The initial Array binding shares the hand-written prototype's host
constructor. Other enabled ordinary globals use their spec heap objects. -/
def ordinaryValue (key : String) : Val :=
  if key == "Array" then .host IntrinsicName.array else .obj (SpecRealm.addr (IntrinsicName.ofPath key))

/-- Each ordinary name enabled by standalone lowering has its exact
intrinsic value and writable descriptor in the initial heap. -/
theorem ordinaryInitial (W : World) (env : Env) (regions : Nat) (display : Display)
    (key : String) (enabled : key ∈ HostProfile.ordinaryBuiltins) :
    let s := initialState W regions display
    let value := ordinaryValue key
    (s.objAt globalObject).bind (fun o => o.props.lookup (.str key)) =
      some (.data value true false true) ∧
    Evaluates s env (.get (.prim .globalObject []) (.str key)) 7 value s := by
  have record : (initialState W regions display).objAt globalObject = some SpecRealm.globalObjectObj := by
    rw [SpecRealm.HeapMap.reservedSlot W regions display (a := globalObject) rfl (by decide)]
    rfl
  have field : SpecRealm.globalObjectObj.props.lookup (.str key) =
      some (.data (ordinaryValue key) true false true) := by
    simp [HostProfile.ordinaryBuiltins] at enabled
    rcases enabled with rfl | rfl | rfl <;> rfl
  exact ⟨by rw [record]; exact field, read key env record rfl field⟩

/-- The pinned realm table gives each modeled integer-view binding its own
writable global data property. -/
private theorem initialGlobalField (kind : IntegerViewKind) :
    SpecRealm.globalObjectObj.props.lookup (.str kind.name) =
      some (.data (.obj (integerViewConstructor kind)) true false true) := by
  cases kind <;> decide

/-- In the fresh heap a bare read and the prototype's constructor link
resolve to the same object. The pinned global table supplies this descriptor. -/
theorem initial (W : World) (env : Env) (regions : Nat) (display : Display) (kind : IntegerViewKind) :
    let s := initialState W regions display
    let ctor := integerViewConstructor kind
    Evaluates s env (.get (.prim .globalObject []) (.str kind.name)) 7 (.obj ctor) s ∧
    (∀ call, getProp call (.obj (integerViewProto kind)) (.str "constructor") s = .ok (.obj ctor) s) ∧
    (s.objAt ctor).bind Obj.code = some (.host kind.identity.handle) ∧
    IntegerViewKind.ofHostHandle? kind.identity.handle = some kind ∧
    IntegerViewKind.ofHostHandle? kind.name = none := by
  have record : (initialState W regions display).objAt globalObject = some SpecRealm.globalObjectObj := by
    rw [SpecRealm.HeapMap.reservedSlot W regions display (a := globalObject) rfl (by decide)]
    rfl
  obtain ⟨ctor, proto⟩ := SpecRealm.HeapMap.integerViewSlots W regions display kind
  refine ⟨read kind.name env record rfl (initialGlobalField kind), fun call => getProp_ownData call proto
    (w := true) (e := false) (c := true) ?_ ?_, ?_, ?_, ?_⟩
  · cases kind <;> rfl
  · cases kind <;> rfl
  · rw [ctor]
    cases kind <;> rfl
  · cases kind <;> rfl
  · cases kind <;> rfl

private theorem compareConstructors (left right : IntegerViewKind) (call : Call W) (s : State W) :
    applyBinary call .strictEq (.obj (integerViewConstructor left)) (.obj (integerViewConstructor right)) s =
      .ok (.bool (left == right)) s := by
  cases left <;> cases right <;> rfl

/-- For every pair of modeled constructors, strict equality of the initial
global reads and equality of the native dispatch handles both coincide with
kind equality. In particular, sharing an element width cannot merge them. -/
theorem initialIdentity (W : World) (env : Env) (regions : Nat) (display : Display)
    (left right : IntegerViewKind) :
    let s := initialState W regions display
    Evaluates s env (.binary .strictEq
      (.get (.prim .globalObject []) (.str left.name))
      (.get (.prim .globalObject []) (.str right.name))) 17 (.bool (left == right)) s ∧
    (left.identity.handle = right.identity.handle ↔ left = right) := by
  obtain ⟨readLeft, _, _, handleLeft, _⟩ := initial W env regions display left
  obtain ⟨readRight, _, _, handleRight, _⟩ := initial W env regions display right
  constructor
  · have compared := Evaluates.binary readLeft readRight
      (fun n => compareConstructors left right (Machine.call n) (initialState W regions display))
    exact compared
  · refine ⟨fun eq => ?_, congrArg (fun k : IntegerViewKind => k.identity.handle)⟩
    rw [eq, handleRight] at handleLeft
    exact Option.some.inj handleLeft.symm

private def replace (key : String) (value : Val) (o : Obj) : Obj :=
  {o with props := setOwn o.props (.str key) (.data value true false true)}

private theorem lookupField {s : State W} {o : Obj} {old : Val} (key : String)
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data old true false true)) :
    lookupProp globalObject (.str key) s = .ok (some (.data old true false true)) s := by
  have enough := State.objectCount_pos_of_objAt record
  cases count : s.objectCount with
  | zero => simp [count] at enough
  | succ n => simp [lookupProp, proxyLookup, hostConstructorLookup, hostConstructorLookupStep,
      count, findOnPrototype, proxyLookupStep, plain, findProp, record, propertyAt, field]

/-- For a present binding the lowering agrees with CoreJS's resolved global
object reference. No complete snapshot is assumed for other names. For
PutValue, this condition is checked in the state after the RHS. -/
theorem objectReference {s : State W} {o : Obj} {old : Val}
    (key : String) (env : Env) (call : Call W) (v : Val)
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data old true false true)) :
    readGlobal call key (.object globalObject) s = .ok old s ∧
    Evaluates s env (.get (.prim .globalObject []) (.str key)) 7 old s ∧
    writeGlobal call key (.object globalObject) v s =
      setProp call (.obj globalObject) (.str key) v s := by
  have found := lookupField key record plain field
  refine ⟨?_, read key env record plain field, ?_⟩
  · rw [readGlobal, M.bind_apply, found]
    exact getProp_ownData call record plain field
  · rw [writeGlobal, M.bind_apply, found]
    rfl

/-- Assignment to an existing ordinary writable global keeps the descriptor
flags and uses the usual write guard. -/
private theorem store {s : State W} {o : Obj} {old : Val} (key : String) (v : Val) (call : Call W)
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str key) = some (.data old true false true)) :
    setProp call (.obj globalObject) (.str key) v s =
      writeObj globalObject (replace key v) s := by
  have lookup := lookupField key record plain field
  have inspect : inspectProxyLookup globalObject (.str key) s = .ok none s := by
    cases found : proxyLookup s globalObject (.str key) with
    | none => simp [inspectProxyLookup, found]
    | some proxy => simp [lookupProp, found, unknown] at lookup
  have direct : inspectProxy (.obj globalObject) s = .ok none s := by
    simp [inspectProxy, State.proxyOf, record, plain]
  have get : getNonProxyObj globalObject s = .ok o s := by
    simp [getNonProxyObj, record, plain]
  simp only [setProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl,
    direct, get, noView]
  rw [setFromWith, setFromWithFuel.eq_1, setFromWithOutcomeFuel.eq_1]
  simp only [M.bind_apply, inspect, direct, ordinarySetOutcome, lookup, setOnReceiverOutcome,
    get, field, ordinarySetWithOwnDescriptorReceiver, defineOwnForSet, defineOwnWith, ordinary, ownIndexWrite, noView,
    Option.isSome_none, Option.isNone_some, Option.getD_some, Bool.and_false, Bool.false_and,
    Bool.false_eq_true, ↓reduceIte]
  change ((writeObj globalObject (replace key v) >>= fun _ => pure SetOutcome.applied) >>=
    SetOutcome.requireSuccess) s = _
  simp only [M.bind_apply]
  cases writeObj globalObject (replace key v) s <;> rfl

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

/-- Check the descriptor after the RHS, allowing earlier replacements.
The store leaves every lexical cell (including saved references) and every
other object (including the constructor) intact. -/
theorem overwrite {s mid : State W} {o : Obj} {old v : Val}
    (key : String) (env : Env) (cost : Nat) (rhs : Expr)
    (evaluated : Evaluates s env rhs cost v mid)
    (record : mid.objAt globalObject = some o)
    (plain : o.proxy = none) (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str key) = some (.data old true false true))
    (unsealed : W.sealedBy globalObject = none) :
    ∃ t, Evaluates s env (.assign (.member (.prim .globalObject []) (.str key)) rhs) (cost + 10) v t ∧
      Evaluates t env (.get (.prim .globalObject []) (.str key)) 7 v t ∧
      t.cells = mid.cells ∧
      ∀ a, a ≠ globalObject → t.objAt a = mid.objAt a := by
  let f := Obj.withWrite (replace key v)
  let t := {mid with heap := mid.heap.modify globalObject.region (·.modify globalObject.index f)}
  have write : modifyObj globalObject f mid = .ok () t := rfl
  have put (call : Call W) : setProp call (.obj globalObject) (.str key) v mid = .ok () t := by
    rw [store _ _ _ record plain ordinary noView field]
    have ne : globalObject ≠ objectProto := by decide
    simp [writeObj, unsealed, State.rootWriteViolation, ne, modifyObj, t, f]
  refine ⟨t, ?_, read key env (modifyObj_self record write) (by simp [f, replace, plain]) ?_,
    rfl, objAt_modify _ _ _⟩
  · rw [show cost + 10 = 3 + cost + 7 by omega]
    exact Evaluates.assignMember (x := .obj globalObject) (i := 3) (fun _ _ => rfl) evaluated
      (fun n => put (Machine.call n))
  · simp [f, replace, lookup_setOwn]

/-- After [PutValue](https://tc39.es/ecma262/#sec-putvalue), compare the
saved value with the actual RHS value. Keep the result of strict equality,
including NaN, host identities and unsupported comparisons. -/
theorem savedComparison {s mid : State W} {o : Obj} {old original replacement : Val} {cell : Addr}
    (key : String) (env : Env) (cost : Nat) (rhs : Expr) (saved : Name)
    (evaluated : Evaluates s env rhs cost replacement mid)
    (binding : env.vars.lookup saved = some cell)
    (captured : mid.cellAt cell = some ⟨some original, false⟩)
    (record : mid.objAt globalObject = some o)
    (plain : o.proxy = none) (ordinary : o.array = false) (noView : o.integerView = none)
    (field : o.props.lookup (.str key) = some (.data old true false true))
    (unsealed : W.sealedBy globalObject = none) :
    ∃ t, Evaluates s env (.assign (.member (.prim .globalObject []) (.str key)) rhs)
        (cost + 10) replacement t ∧
      ∀ n, (run (n + 12) (.expr env (.binary .strictEq (.var saved)
        (.get (.prim .globalObject []) (.str key))), []) >>= Ret.val?) t =
          applyBinary (Machine.call (n+1)) .strictEq original replacement t := by
  obtain ⟨t, assigned, fresh, cells, _⟩ :=
    overwrite key env cost rhs evaluated record plain ordinary noView field unsealed
  have kept : t.cellAt cell = mid.cellAt cell := by simp only [State.cellAt, cells]
  exact ⟨t, assigned, (savedValue binding (kept.trans captured)).binaryResult fresh .strictEq⟩

end CoreJS.WritableGlobal

end
