module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.ClassOrigin

public section

namespace CoreJS

variable {W : World}

/-- A heap argument needs a live object of any kind. A primitive,
dangling address or unclassified host handle cannot supply this evidence. -/
theorem objectIdentityEligible_iff (s : State W) (arg : Val) :
    objectIdentityEligible s arg = true ↔
      (∃ name, arg = .host name ∧ intrinsicType? name = some .function) ∨
      (∃ a o, arg = .obj a ∧ s.objAt a = some o) := by
  cases arg with
  | obj a =>
    cases found : s.objAt a <;> simp [objectIdentityEligible, found]
  | _ => simp [objectIdentityEligible]

theorem hostAnswers_object (s : State W) (this : Val) (args : List Val) :
    hostAnswers s IntrinsicName.object this args = objectIdentityEligible s (args.headD .undef) := by
  have untyped : IntrinsicName.object.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have skipped : (regexpWordReplacement? s IntrinsicName.object this args).isSome = false := by
    unfold regexpWordReplacement?
    split <;> rfl
  unfold hostAnswers
  rw [untyped, skipped]
  cases objectIdentityEligible s (args.headD .undef) <;> rfl

/-- The actual ordinary dispatcher returns the first argument unchanged,
without even handing the world a handle. Otherwise it runs the original
conversation with the full receiver and argument list. -/
theorem callFn_object (s : State W) (n : Nat) (this : Val) (args : List Val) :
    callFn (n + 1) (.host IntrinsicName.object) this args s =
      if objectIdentityEligible s (args.headD .undef) then .ok (args.headD .undef) s
      else (do
        let receiver ← toW this
        let argv ← args.mapM toW
        converse n hostCode [] (.host IntrinsicName.object receiver argv false)) s := by
  have other : CollectionCall.local? IntrinsicName.object this args = none := by cases this <;> rfl
  change hostInvoke (fun run => run) (converse n) IntrinsicName.object this args s = _
  simp only [hostInvoke, other, M.bind_apply, getState, hostAnswers_object,
    show IntrinsicName.resumesGenerator IntrinsicName.object = false from rfl, Bool.and_false,
    show (IntrinsicName.object == Object.getOwnPropertyDescriptorsHandle) = false from rfl,
    show (IntrinsicName.object == Object.hasOwnHandle) = false from rfl, Bool.false_eq_true, ↓reduceIte]
  change (if objectIdentityEligible s (args.headD .undef) then objectIdentity (args.headD .undef)
    else _) s = _
  cases h : objectIdentityEligible s (args.headD .undef) <;>
    simp only [Bool.false_eq_true, ↓reduceIte, objectIdentity, h, M.bind_apply]

/-- The state is the one after evaluating every argument. No prototype,
descriptor, getter, host handle or fresh object is needed for this call. -/
theorem callFn_object_ordinary {s : State W} {a : Addr} {o : Obj}
    (found : s.objAt a = some o) (ordinary : o.kind = .ordinary)
    (n : Nat) (this : Val) (rest : List Val) :
    callFn (n + 1) (.host IntrinsicName.object) this (.obj a :: rest) s = .ok (.obj a) s := by
  rw [callFn_object]
  simp [objectIdentityEligible, found, ordinary, Obj.proxy, ObjKind.proxy?]

/-- Resolve the original operations first. Preventing extensions through
the returned alias changes the object at the original address. Reading
through that address observes the change. The write is in a non-root
region, so it cannot violate a sealed intrinsic or root-key promise. -/
theorem callFn_object_preventExtensions {s : State W} {a : Addr} {o : Obj}
    (found : s.objAt a = some o) (ordinary : o.kind = .ordinary)
    (outside : a.region ≠ 0) (n : Nat) (this : Val) (rest : List Val) :
    ∃ t, (do
      let alias ← callFn (n + 1) (.host IntrinsicName.object) this (.obj a :: rest)
      callFn (n + 1) (.host Object.preventExtensionsHandle) (.host IntrinsicName.object) [alias] : M W Val) s =
        .ok (.obj a) t ∧
      callFn (n + 1) (.host Object.isExtensibleHandle) (.host IntrinsicName.object) [.obj a] t =
        .ok (.bool false) t ∧
      t.objAt a = some (o.withWrite Obj.preventExtensions) ∧ t.cells = s.cells ∧ t.world = s.world ∧
      ∀ b, b ≠ a → t.objAt b = s.objAt b := by
  let t := { s with heap := s.heap.modify a.region (·.modify a.index (Obj.withWrite Obj.preventExtensions)) }
  have write : modifyObj a (Obj.withWrite Obj.preventExtensions) s = .ok () t := rfl
  have after := modifyObj_self found write
  have plain : o.proxy = none := by simp [Obj.proxy, ordinary, ObjKind.proxy?]
  refine ⟨t, ?_, ?_, after, rfl, rfl, objAt_modify _ _ _⟩
  · rw [M.bind_apply, callFn_object_ordinary found ordinary]
    change integrityCall (.preventExtensions false) (.obj a) s = _
    simp only [integrityCall, M.bind_apply, getNonProxyObj, found, plain, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, writeObj_of_region outside, write]
    rfl
  · change integrityCall (.isExtensible false) (.obj a) t = _
    have proxy : (o.withWrite Obj.preventExtensions).proxy = none := by
      rw [Obj.withWrite_proxy]
      exact plain
    simp only [integrityCall, M.bind_apply, getNonProxyObj, after, proxy, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, Obj.withWrite_extensible]
    rfl

/-- Construction of an ambient host value sends the actual new target and all arguments to
the world even when the first argument qualifies for ordinary identity. -/
theorem constructTarget_object (n : Nat) (target : Val) (args : List Val) :
    constructTarget (W := W) (n + 1) target (.host IntrinsicName.object) args =
      (do
        let receiver ← toW target
        let argv ← args.mapM toW
        hostConstructed IntrinsicName.object
          (← converse n hostCode [] (.host IntrinsicName.object receiver argv true))) := by
  have original : hostNewTarget W.errorRealm IntrinsicName.object target = target := by
    cases W.errorRealm <;> rfl
  change hostNew (converse n) IntrinsicName.object target args = _
  rw [hostNew, original]

/-- The two evaluators select the direct case by heap identity. Even a
host target with the very same code name, or another heap function with
that code, goes through the original conversation with the actual target. -/
theorem construct_heap_object {s : State W} {a : Addr} {o : Obj}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.host IntrinsicName.object))
    (mode : Machine.Mode) (n : Nat) (target : Val) (args : List Val) :
    constructTarget (n + 1) target (.obj a) args s =
      (if target = .obj a then constructDirectObject a args
       else hostNew (converse n) IntrinsicName.object target args) s ∧
    Machine.construct mode (n + 1) target (.obj a) args s =
      (if target = .obj a then constructDirectObject a args
       else hostNew (Machine.converse mode n) IntrinsicName.object target args) s := by
  have notCollection : (IntrinsicName.object == CollectionKind.map.identity ||
      IntrinsicName.object == CollectionKind.set.identity) = false := by decide
  simp only [constructTarget, Machine.construct, dispatchConstruct, M.bind_apply, getNonProxyObj, found, plain, code,
    Option.isSome_none, Bool.false_eq_true, ↓reduceIte, beq_self_eq_true, Bool.true_and, beq_iff_eq,
    notCollection, and_self]

/-- The evaluated argument list may include effects such as replacing the
global Object. Neither evaluator rereads that binding, allocates a receiver
or changes any part of the post-argument state for a live object. -/
theorem construct_object_alias {s : State W} {o value : Obj} {a : Addr}
    (found : s.objAt (SpecRealm.addr IntrinsicName.object) = some o) (plain : o.proxy = none)
    (code : o.code = some (.host IntrinsicName.object)) (live : s.objAt a = some value)
    (mode : Machine.Mode) (n : Nat) (rest : List Val) :
    let ctor := Val.obj (SpecRealm.addr IntrinsicName.object)
    constructTarget (n + 1) ctor ctor (.obj a :: rest) s = .ok (.obj a) s ∧
    Machine.construct mode (n + 1) ctor ctor (.obj a :: rest) s = .ok (.obj a) s := by
  have direct : constructDirectObject (SpecRealm.addr IntrinsicName.object) (.obj a :: rest) s =
      .ok (.obj a) s := by
    simp only [constructDirectObject, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte]
    change objectIdentity (.obj a) s = _
    simp [objectIdentity, objectIdentityEligible, live]
  simpa only [↓reduceIte, direct] using
    construct_heap_object found plain code mode n (.obj (SpecRealm.addr IntrinsicName.object)) (.obj a :: rest)

/-- With an active allocation region, absent, undefined and null inputs
produce a fresh ordinary object with the realm's Object prototype. -/
theorem construct_object_nullish {s : State W} {o : Obj} {row : Array Obj}
    (found : s.objAt (SpecRealm.addr IntrinsicName.object) = some o) (plain : o.proxy = none)
    (code : o.code = some (.host IntrinsicName.object)) (region : s.heap[s.region]? = some row)
    (mode : Machine.Mode) (n : Nat) (args : List Val)
    (nullish : args.headD .undef = .undef ∨ args.headD .undef = .null) :
    let ctor := Val.obj (SpecRealm.addr IntrinsicName.object)
    ∃ a, ∃ t : State W, s.objAt a = none ∧ t.objAt a = some { proto := some objectProto, props := [] } ∧
      Extends s t ∧ constructTarget (n + 1) ctor ctor args s = .ok (.obj a) t ∧
      Machine.construct mode (n + 1) ctor ctor args s = .ok (.obj a) t := by
  let obj : Obj := { proto := some objectProto, props := [] }
  let a : Addr := ⟨s.region, row.size⟩
  let t := { s with heap := s.heap.set! s.region (row.push obj) }
  have allocated : alloc obj s = .ok a t := by rw [alloc, region]
  refine ⟨a, t, (alloc_ok allocated).1, alloc_objAt allocated, (alloc_ok allocated).2, ?_⟩
  have direct : constructDirectObject (SpecRealm.addr IntrinsicName.object) args s = .ok (.obj a) t := by
    have empty : (args.headD .undef == .undef || args.headD .undef == .null) = true := by
      simpa only [Bool.or_eq_true, beq_iff_eq] using nullish
    simp only [constructDirectObject, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte, empty,
      M.bind_apply, alloc, region]
    rfl
  simpa only [↓reduceIte, direct] using
    construct_heap_object found plain code mode n (.obj (SpecRealm.addr IntrinsicName.object)) args

/-- A default derived constructor keeps the original new target, including
a further subclass. Even if an explicit new target is the parent itself,
the comparison happens against the resolved parent, never the child. -/
theorem constructTarget_derived_object {s : State W} {child parent : Addr} {c p : Obj}
    (classAt : s.objAt child = some c) (plain : c.proxy = none) (derived : c.code = some .derived)
    (link : c.proto = some parent) (baseAt : s.objAt parent = some p) (direct : p.proxy = none)
    (base : p.code = some (.host IntrinsicName.object)) (n : Nat) (target : Val) (args : List Val) :
    constructTarget (n + 2) target (.obj child) args s =
      (if target = .obj parent then constructDirectObject parent args
       else constructTarget (n + 1) target (.host IntrinsicName.object) args) s := by
  have capable : isConstructor (.obj parent) s = .ok true s := by
    simp only [isConstructor, M.bind_apply, getNonProxyObj, baseAt, direct, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, base]
    rfl
  rw [constructTarget, dispatchConstruct, M.bind_apply]
  simp only [getNonProxyObj, classAt, plain, derived, Option.isSome_none, Bool.false_eq_true,
    ↓reduceIte, link, constructParent, M.bind_apply, capable]
  exact (construct_heap_object baseAt direct base true n target args).1

/-- This concerns the resolved intrinsic, independently of a later read of
the writable property. Conversion preserves the full post-argument state,
and equality against any catalogued identity uses the exact handle. -/
theorem object_defineProperty (s : State W) (n : Nat) (this : Val) (rest : List Val) :
    typeOf s (.host Object.definePropertyHandle) = .ok "function" ∧
    (∀ other, (intrinsicType? other).isSome = true →
      strictEq (.host Object.definePropertyHandle) (.host other) W.hostObject =
        .ok (Object.definePropertyHandle == other)) ∧
    callFn (n + 1) (.host IntrinsicName.object) this (.host Object.definePropertyHandle :: rest) s =
      .ok (.host Object.definePropertyHandle) s := by
  have known : intrinsicType? Object.definePropertyHandle = some .function := rfl
  refine ⟨rfl, ?_, ?_⟩
  · intro other classified
    simp [strictEq, known, classified]
    rfl
  · rw [callFn_object]
    simp [objectIdentityEligible, known]

/-- Even a world that reports "function" for an unclassified handle must
still answer the Object call. Keep the receiver and all evaluated arguments. -/
theorem callFn_object_unclassified (s : State W) (n : Nat) (this : Val) (rest : List Val)
    {name : String} (unknown : intrinsicType? name = none) :
    callFn (n + 1) (.host IntrinsicName.object) this (.host name :: rest) s =
      (do
        let receiver ← toW this
        let argv ← (Val.host name :: rest).mapM toW
        converse n hostCode [] (.host IntrinsicName.object receiver argv false)) s := by
  rw [callFn_object]
  simp [objectIdentityEligible, unknown]

end CoreJS

end
