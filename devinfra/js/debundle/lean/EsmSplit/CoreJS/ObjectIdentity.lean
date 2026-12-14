module

public import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.ClassOrigin

public section

namespace CoreJS

variable {W : World}

/-- A heap argument needs a live non-proxy object with code, ordinary
kind or the strict arguments slot. A primitive, dangling address or
unclassified host handle cannot supply this evidence. -/
theorem objectIdentityEligible_iff (s : State W) (arg : Val) :
    objectIdentityEligible s arg = true ↔
      (∃ name, arg = .host name ∧ knownHostFunction W name = true) ∨
      (∃ a o, arg = .obj a ∧ s.objAt a = some o ∧ o.proxy = none ∧
        ((o.code.isSome = true ∨ o.kind = .ordinary) ∨ o.strictArguments = true)) := by
  cases arg with
  | obj a =>
    cases found : s.objAt a <;> simp [objectIdentityEligible, found]
  | _ => simp [objectIdentityEligible]

theorem hostAnswers_object (s : State W) (this : Val) (args : List Val) :
    hostAnswers s IntrinsicName.object this args = objectIdentityEligible s (args.headD .undef) := by
  have untyped : IntrinsicName.object.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have skipped : regexpWordReplaceEligible s IntrinsicName.object this args = false := by
    unfold regexpWordReplaceEligible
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

/-- Construction still sends the actual new target and all arguments to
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

/-- A default derived constructor reaches the same Object construction
path through its current heap parent. Keep the original new target,
including when it is a further subclass. -/
theorem constructTarget_derived_object {s : State W} {child parent : Addr} {c p : Obj}
    (classAt : s.objAt child = some c) (plain : c.proxy = none) (derived : c.code = some .derived)
    (link : c.proto = some parent) (baseAt : s.objAt parent = some p) (direct : p.proxy = none)
    (base : p.code = some (.host IntrinsicName.object)) (n : Nat) (target : Val) (args : List Val) :
    constructTarget (n + 2) target (.obj child) args s =
      constructTarget (n + 1) target (.host IntrinsicName.object) args s := by
  have capable : isConstructor (.obj parent) s = .ok true s := by
    simp only [isConstructor, M.bind_apply, getNonProxyObj, baseAt, direct, Option.isSome_none,
      Bool.false_eq_true, ↓reduceIte, base]
    rfl
  simp only [constructTarget, M.bind_apply, getNonProxyObj, classAt, plain, derived,
    Option.isSome_none, Bool.false_eq_true, ↓reduceIte, link, constructParent, capable, baseAt, direct, base]
  rfl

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
    simp [objectIdentityEligible, knownHostFunction, known]

/-- An explicitly identified host constructor is already an object.
All argument evaluation precedes this call, which leaves the state intact. -/
theorem callFn_object_observedConstructor (s : State W) (n : Nat) (this : Val) (rest : List Val)
    {name : String} {host : HostObjectIdentity}
    (found : W.hostObject name = some host) (original : host.identity = name)
    (ordinary : host.htmlDda = false) (measured : host.observedConstructor = true) :
    callFn (n + 1) (.host IntrinsicName.object) this (.host name :: rest) s = .ok (.host name) s := by
  rw [callFn_object]
  simp [objectIdentityEligible, knownHostFunction, found, original, ordinary, measured]

/-- Even a world that reports "function" for an unclassified handle must
still answer the Object call. Keep the receiver and all evaluated arguments. -/
theorem callFn_object_unclassified (s : State W) (n : Nat) (this : Val) (rest : List Val)
    {name : String} (unknown : knownHostFunction W name = false) :
    callFn (n + 1) (.host IntrinsicName.object) this (.host name :: rest) s =
      (do
        let receiver ← toW this
        let argv ← (Val.host name :: rest).mapM toW
        converse n hostCode [] (.host IntrinsicName.object receiver argv false)) s := by
  rw [callFn_object]
  simp [objectIdentityEligible, unknown]

end CoreJS

end
