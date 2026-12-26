module

public import Checker.Machine.Footprint.Run

public section

/-! [[Call]] and [[Construct]] on an intrinsic that the evaluator answers itself.

The callee is a value here, however the program reached it. A read of a
promised global or method is one way (`Footprint.HostRead`). The host takes no
part in these operations, so they need no promise of their own. An argument that
the operation would inspect in the host, a throw that allocates a realm's
error object, and every other host function give no footprint. -/

namespace Debundle.Checker.Footprint

open CoreJS HostFree

variable {s : Probe}

/-- The dispatcher reaches the intrinsic's own operation in every state. -/
private theorem call_answered {w : World} {n : Nat} {name : String} {this : Val} {args : List Val} {m : M w Val}
    (dispatch : (Machine.call (n+1) (.host name) this args : M w Val) =
      hostInvoke (fun run => run) (Machine.converse n) name this args)
    (descriptors : (name == Object.getOwnPropertyDescriptorsHandle) = false)
    (hasOwn : (name == Object.hasOwnHandle) = false)
    (collection : CollectionCall.local? name this args = none)
    (generator : IntrinsicName.resumesGenerator name = false)
    (replacement : ∀ t : State w, regexpWordReplacement? t name this args = none)
    (answers : ∀ t : State w, hostAnswers t name this args none = true)
    (operation : hostCallWith name this args none = m) :
    Machine.call (n+1) (.host name) this args = m := by
  rw [dispatch]
  funext t
  simp only [hostInvoke, descriptors, hasOwn, collection, M.bind_apply, getState, generator, Bool.and_false,
    replacement, answers, Bool.false_eq_true, ↓reduceIte, operation]

/-- The conditions of `call_answered` that a literal name decides. -/
local macro "answered" receiver:ident : tactic => `(tactic|
  exact call_answered rfl (by decide) (by decide) (by cases $receiver:ident <;> rfl) (by decide)
    (fun _ => by unfold regexpWordReplacement?; split <;> rfl) (fun _ => rfl) rfl)

/-- For an operation that inspects its first argument, which must not belong to the host. -/
private def inspectable : Val → Bool
  | .host _ | .error .. => false
  | _ => true

local macro "answered" receiver:ident "inspecting" known:ident : tactic => `(tactic|
  exact call_answered rfl (by decide) (by decide) (by cases $receiver:ident <;> rfl) (by decide)
    (fun _ => by unfold regexpWordReplacement?; split <;> rfl)
    (fun _ => by
      unfold hostAnswers
      revert $known:ident
      generalize List.headD _ _ = v
      cases v <;> first | (intro h; cases h; done) | (intro _; rfl)) rfl)

/-! ## Operations -/

private def allocate? (o : Obj) (f : Addr → Val) : Search (Run s (fun w => (f <$> alloc o : M w Val))) := do
  return (← (← alloc? o).then_ (g := fun w a => (pure (f a) : M w Val)) fun _ _ => blind_pure _).cast
    fun _ _ _ _ => by rw [map_eq_pure_bind]

private def newSymbol? : Search (Run s (fun w => (allocSymbol : M w Val))) :=
  allocate? { proto := none, props := [] } fun a => .symbol (.fresh a)

private def described? (v : Val) : Search (Run s (fun w => (lift (toStr v) >>= fun _ => allocSymbol : M w Val))) := do
  (← Run.ofBlind fun _ => blind_lift _).bind fun _ => newSymbol?

private def symbolCreate? (v : Val) : Search (Run s (fun w => (symbolCreate v : M w Val))) :=
  match v with
  | .undef => newSymbol?
  | .null => described? .null
  | .bool b => described? (.bool b)
  | .num n => described? (.num n)
  | .bigint n => described? (.bigint n)
  | .str text => described? (.str text)
  | _ => failure

private def symbolKeyFor? (v : Val) : Search (Run s (fun w => (symbolKeyFor v : M w Val))) :=
  match v with
  | .symbol (.registered key) => return .ret (Val.str key)
  | .symbol (.wellKnown _) => return .ret Val.undef
  | .symbol (.fresh _) => return .ret Val.undef
  | _ => failure

/-- The array that ArrayCreate or the element list of `Array(...)` gives, unless the length is invalid. -/
private def constructedArray? : List Val → Option Obj
  | [.num n] =>
    let length := (Num.truncInt n).toNat
    if n == Float.ofNat length && length ≤ 4294967295 then some (constructedArrayObject length []) else none
  | args => if args.length ≤ 4294967295 then some (constructedArrayObject args.length args) else none

private theorem constructArray_object {w : World} {args : List Val} {o : Obj} (h : constructedArray? args = some o) :
    (constructArray args : M w Val) = .obj <$> alloc o := by
  unfold constructArray
  unfold constructedArray? at h
  split at h
  · dsimp only at h ⊢
    split at h <;> cases h
    rename_i valid
    rw [ite_eq_left valid]
  · split at h <;> cases h
    rename_i valid
    split
    · simp_all
    · rw [ite_eq_left valid]

def constructArray? (args : List Val) : Search (Run s (fun w => (constructArray args : M w Val))) :=
  match made : constructedArray? args with
  | none => failure
  | some o => do return (← allocate? o .obj).cast fun _ _ _ _ => by rw [constructArray_object made]

def constructRegExp? (args : List Val) : Search (Run s (fun w => (constructRegExp args : M w Val))) :=
  match parsed : regexpConstructorData args with
  | .error _ => failure
  | .ok data => do
    return (← allocate? (regexpObject data) .obj).cast fun _ _ _ _ => by simp only [constructRegExp, parsed]

private def arrayIsArray? (v : Val) : Search (Run s (fun w => (arrayIsArray v : M w Val))) :=
  match v with
  | .obj a =>
    match found : s.objAt a with
    | none => failure
    | some o =>
      if plain : o.proxy = none then
        return ⟨[.object a], [], .ok (.bool o.array), fun w t _ agree => ⟨trivial, fun _ => by
          have here := (agree.object (a := a) (by simp)).trans (s.state_objAt a ▸ found)
          simp only [arrayIsArray, arrayBrand, M.bind_apply, inspectProxy, State.proxyOf, here, Option.bind_some, plain,
            getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
          rfl⟩⟩
      else failure
  | .undef | .null | .bool _ | .num _ | .bigint _ | .str _ | .symbol _ => return .ret (Val.bool false)
  | .host _ | .error .. => failure

private def objectCreate? (args : List Val) : Search (Run s (fun w => (objectCreate args : M w Val))) :=
  match parent : args.getD 0 .undef, rest : args.getD 1 .undef with
  | .null, .undef => do
    return (← allocate? { proto := none, props := [] } .obj).cast fun _ _ _ _ => by
      simp only [objectCreate, parent, rest, pure_bind]; rfl
  | .obj p, .undef => do
    return (← allocate? { proto := some p, props := [] } .obj).cast fun _ _ _ _ => by
      simp only [objectCreate, parent, rest, requireObj, map_pure, pure_bind]; rfl
  | _, _ => failure

/-- Rewrite an object of the program's own, and return a value the write does not depend on. -/
private def rewrite? (a : Addr) (f : Obj → Obj) (v : Val) (own : a.region ≠ 0) :
    Search (Run s (fun w => (do writeObj a f; pure v : M w Val))) := do
  return (← (← modifyObj? a (Obj.withWrite f)).then_ (g := fun w _ => (pure v : M w Val)) fun _ _ => blind_pure _).cast
    fun _ _ _ _ => by rw [writeObj_of_region own]

/-- Refuse when a check on the object's unmodeled parts would. -/
private def unless? {c : Bool} {why : String} {m : ∀ w, M w Val} (run : Search (Run s m)) :
    Search (Run s (fun w => if c = true then unknown why else m w)) :=
  Run.branch (fun _ => failure) fun _ => run

private def objectFreeze? (v : Val) : Search (Run s (fun w => (objectFreeze v : M w Val))) :=
  match v with
  | .obj a =>
    if own : a.region ≠ 0 then do
      (← object? a).bind fun _ => unless? (unless? (rewrite? a Obj.freeze (.obj a) own))
    else failure
  | .undef => return .ret Val.undef
  | .null => return .ret Val.null
  | .bool b => return .ret (Val.bool b)
  | .num n => return .ret (Val.num n)
  | .bigint n => return .ret (Val.bigint n)
  | .str text => return .ret (Val.str text)
  | .symbol id => return .ret (Val.symbol id)
  | .host _ | .error .. => failure

private def integrityCall? (op : IntegrityCall) (v : Val) : Search (Run s (fun w => (integrityCall op v : M w Val))) :=
  match op, v with
  | .preventExtensions reflect, .obj a =>
    if own : a.region ≠ 0 then do
      (← object? a).bind fun _ => rewrite? a Obj.preventExtensions (if reflect then .bool true else .obj a) own
    else failure
  | .isExtensible _, .obj a => do (← object? a).bind fun o => pure (.ret (Val.bool o.extensible))
  | .seal, .obj a =>
    if own : a.region ≠ 0 then do
      (← object? a).bind fun _ => unless? (unless? (rewrite? a Obj.seal (.obj a) own))
    else failure
  | .test level, .obj a => do
    (← object? a).bind fun o => unless? (unless? (pure (.ret (Val.bool (o.testIntegrity level)))))
  | _, _ => failure

/-! ## Dispatch -/

private theorem call_integrity {w : World} {n : Nat} {name : String} {receiver : Val} {args : List Val} {op : IntegrityCall}
    (h : IntegrityCall.ofIntrinsic? name = some op) (known : inspectable (args.headD .undef) = true) :
    (Machine.call (n+1) (.host name) receiver args : M w Val) = integrityCall op (args.headD .undef) := by
  unfold IntegrityCall.ofIntrinsic? at h
  split at h <;> cases h <;> answered receiver inspecting known

/-- [[Call]] on a host function. -/
def callIntrinsic? (n : Nat) (name : String) (receiver : Val) (args : List Val) :
    Search (Run s (fun w => (Machine.call (n+1) (.host name) receiver args : M w Val))) :=
  match name with
  | IntrinsicName.symbol => do
    return (← symbolCreate? (args.headD .undef)).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | IntrinsicName.symbolFor => do
    return (← (← Run.ofBlind fun _ => blind_lift (toStr (args.headD .undef))).then_
      (g := fun w key => (pure (.symbol (.registered key)) : M w Val)) fun _ _ => blind_pure _).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | IntrinsicName.symbolKeyFor => do
    return (← symbolKeyFor? (args.headD .undef)).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | IntrinsicName.array => do
    return (← constructArray? args).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | IntrinsicName.regExp => do
    return (← constructRegExp? args).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | Object.createHandle => do
    return (← objectCreate? args).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | "%String%" => do
    return (← (← Run.ofBlind fun _ => blind_lift (stringCallText (args.headD (.str "")))).then_
      (g := fun w text => (pure (.str text) : M w Val)) fun _ _ => blind_pure _).cast fun _ _ _ _ => by
      rw [show Machine.call (n+1) _ receiver args = _ by answered receiver]; rfl
  | Array.isArrayHandle =>
    if known : inspectable (args.headD .undef) = true then do
      return (← arrayIsArray? (args.headD .undef)).cast fun _ _ _ _ => by
        rw [show Machine.call (n+1) _ receiver args = _ by answered receiver inspecting known]; rfl
    else failure
  | Object.freezeHandle =>
    if known : inspectable (args.headD .undef) = true then do
      return (← objectFreeze? (args.headD .undef)).cast fun _ _ _ _ => by
        rw [show Machine.call (n+1) _ receiver args = _ by answered receiver inspecting known]; rfl
    else failure
  | name =>
    match op : IntegrityCall.ofIntrinsic? name with
    | none => failure
    | some call =>
      if known : inspectable (args.headD .undef) = true then do
        return (← integrityCall? call (args.headD .undef)).cast fun _ _ _ _ => by rw [call_integrity op known]
      else failure

/-! ## Construct -/

/-- Without an iterable, the constructor reads neither an adder nor an iterator. -/
private def noEntries : List Val → Bool
  | [] | .undef :: _ | .null :: _ => true
  | _ => false

private theorem constructHost_empty {w : World} {other : M w Val} (k : CollectionKind) {args : List Val}
    (empty : noEntries args = true) :
    constructHost other k.identity (.host k.identity) args = .obj <$> alloc (collectionObject k) := by
  cases k <;> rcases args with _ | ⟨_ | _, _⟩ <;> first | (cases empty; done) | rfl

private theorem construct_host {w : World} (n : Nat) (name : String) (args : List Val) :
    (Machine.construct (n+1) (.host name) (.host name) args : M w Val) =
      constructHost (hostNew (Machine.converse n) name (.host name) args) name (.host name) args := rfl

/-- [[Construct]] on a host function, as its own new target. -/
private def constructIntrinsic? (n : Nat) (name : String) (args : List Val) :
    Search (Run s (fun w => (Machine.construct (n+1) (.host name) (.host name) args : M w Val))) :=
  if array : name = IntrinsicName.array then do
    return (← constructArray? args).cast fun _ _ _ _ => by subst array; rw [construct_host]; rfl
  else if regExp : name = IntrinsicName.regExp then do
    return (← constructRegExp? args).cast fun _ _ _ _ => by subst regExp; rw [construct_host]; rfl
  else
    match CollectionKind.all.find? (·.identity = name) with
    | none => failure
    | some k =>
      if known : k.identity = name ∧ noEntries args = true then do
        return (← allocate? (collectionObject k) .obj).cast fun _ _ _ _ => by
          rw [construct_host, ← known.1, constructHost_empty k known.2]
      else failure

/-- `new` on a value that is already evaluated. -/
def construct? : (n : Nat) → (callee : Val) → (args : List Val) →
    Search (Run s (fun w => (Machine.construct n callee callee args : M w Val)))
  | 0, _, _ => return ⟨[], [], .fuel, fun _ _ _ _ => ⟨trivial, fun _ => rfl⟩⟩
  | n+1, .host name, args => constructIntrinsic? n name args
  | _+1, _, _ => failure

end Debundle.Checker.Footprint
end
