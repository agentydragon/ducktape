module

public import CoreJS.HostContract.Promise

public section

namespace Debundle.Checker.FreshGlobal

open CoreJS

/-- In the fresh ECMAScript reference realm no standard global or inherited
Object.prototype name has this form. In particular, exclude the legacy
double-underscore suffix names such as __proto__. -/
def eligible (key : String) : Bool :=
  key != "globalThis" && key.startsWith "__" && !key.endsWith "_" &&
    (key.drop 2).toString.toList.all fun c => c.isAlphanum || c == '_'

/-- Reference observations are installed before ordinary host observations
are specialized. Neither binding lookup, typeof nor property lookup may
be shadowed by a stable observation for a selected key. -/
def compatible (ps : List HostPromise) (keys : List String) (compile : Bool) : Bool :=
  let facts := HostPromise.premisesFor ps
  let global := ps.contains .ecmascriptGlobal
  (!compile || global) && (!global || ps.contains .ecmascript) &&
    ps.all (fun p => p == .ecmascript || p == .ecmascriptGlobal || p == .intrinsic .objectFreeze) &&
    keys.all fun key =>
      (facts.refs.lookup (.binding key)).isNone &&
      (facts.refs.lookup (.property (.embedder "globalThis") key)).isNone &&
      (facts.typeofBindings.lookup key).isNone

theorem compile_requires_isolation {ps keys} (ok : compatible ps keys true = true) :
    HostPromise.ecmascriptGlobal ∈ ps ∧ HostPromise.ecmascript ∈ ps := by
  simp [compatible] at ok
  grind

/-- Specialization preserves the selected slot observations in every
state, including after writes through aliases. -/
theorem specialize_slot {ps keys compile key} (ok : compatible ps keys compile = true)
    (selected : key ∈ keys) (w : World) (s : w.σ) :
    let actual := (HostPromise.premisesFor ps).specialize w
    actual.observeRef (.binding key) s = w.observeRef (.binding key) s ∧
    actual.observeRef (.property (.embedder "globalThis") key) s = w.observeRef (.property (.embedder "globalThis") key) s ∧
    actual.globalTypeof key s = w.globalTypeof key s := by
  simp only [compatible, Bool.and_eq_true, List.all_eq_true, Option.isNone_iff_eq_none] at ok
  obtain ⟨⟨binding, property⟩, tag⟩ := ok.2 key selected
  simp [World.observeRef, HostPremises.specialize, HostPremises.absentRef, HostPremises.absent, binding, property, tag]
  constructor
  · cases w.hostRef (.binding key) s <;> rfl
  · cases w.hostRef (.property (.embedder "globalThis") key) s <;> rfl

/-- The evaluator supplies callability when handing an object to the host. -/
private def slotTag : HostWrite → String
  | .prim .undef => "undefined"
  | .prim .null => "object"
  | .prim (.num _) => "number"
  | .prim (.bigint _) => "bigint"
  | .prim (.bool _) => "boolean"
  | .prim (.str _) => "string"
  | .handle _ callable => if callable then "function" else "object"

private abbrev Slots := List (String × HostWrite)

/-- Bare identifiers use HostValue, which cannot name a handed object.
A missing binding must not yield the value of a present undefined slot. -/
private def binding : Option HostWrite → Option HostValue
  | some (.prim .undef) => some .undef
  | some (.prim (.num n)) => some (.number n.toBits)
  | _ => none

private def store (slots : Slots) (key : String) (value : HostWrite) : Slots :=
  (key, value) :: slots.filter (fun p => p.1 != key)

private def owns (keys : List String) (owner : HostIdentity) (key : String) : Bool :=
  owner == .embedder "globalThis" && eligible key && keys.contains key

/-- Select a fresh startup witness, never a stable read promise. Keep the
ordinary host conversation and a separate table of own data properties.
Only the evaluator can supply a handle. A handed object stays live across
host calls; an explicit undefined write still creates the property. -/
def world (base : World) (keys : List String) : World where
  σ := base.σ × Slots
  init := (base.init, [])
  proxyBudget := base.proxyBudget
  sealed := base.sealed
  absentRootKeys := keys.map (fun key => (.str key, "fresh global prototype:" ++ key)) ++ base.absentRootKeys
  errorRealm := base.errorRealm
  step := fun f t args s => let (v, next) := base.step f t args s.1; (v, next, s.2)
  talk := fun msg s => let (v, next) := base.talk msg s.1; (v, next, s.2)
  integerElement := fun a n s => base.integerElement a n s.1
  globalTypeof := fun name s =>
    if name == "globalThis" then some (.ret (.str "object"), s)
    else if owns keys (.embedder "globalThis") name then
      some (.ret (.str (JSString.text (((s.2.lookup name).map slotTag).getD "undefined"))), s)
    else (base.globalTypeof name s.1).map fun (v, next) => (v, next, s.2)
  hostObject := fun name =>
    if name == .embedder "globalThis" then some { identity := name } else base.hostObject name
  hostTypeof := fun name => if name == .embedder "globalThis" then some "object" else base.hostTypeof name
  hostRef := fun ref s =>
    match ref with
    | .binding "globalThis" | .property (.embedder "globalThis") "globalThis" => some (.identity (.embedder "globalThis"), s)
    | .binding name =>
      if owns keys (.embedder "globalThis") name then (binding (s.2.lookup name)).map (·, s)
      else (base.hostRef ref s.1).map fun (v, next) => (v, next, s.2)
    | .property owner key =>
      if owns keys owner key then none
      else (base.hostRef ref s.1).map fun (v, next) => (v, next, s.2)
    | _ => (base.hostRef ref s.1).map fun (v, next) => (v, next, s.2)
  hostGetValue := fun owner key s =>
    if owns keys owner key then some (((s.2.lookup key).map HostWrite.value).getD (.prim .undef), s)
    else (base.hostGetValue owner key s.1).map fun (v, next) => (v, next, s.2)
  hostSet := fun owner key value s =>
    if owns keys owner key then some (.ret .undef, s.1, store s.2 key value)
    else (base.hostSet owner key value s.1).map fun (v, next) => (v, next, s.2)
  hostInObject := fun owner => owner == .embedder "globalThis" || base.hostInObject owner
  hostIn := fun owner key s =>
    if owns keys owner key then some ((s.2.lookup key).isSome, s)
    else (base.hostIn owner key s.1).map fun (v, next) => (v, next, s.2)

/-- Optional host names absent in a clean ECMAScript realm. No intrinsic,
inherited key or writable scratch slot belongs to this set. -/
def optionalHost (name : String) : Bool :=
  !eligible name &&
    ["navigator", "document", "window", "process", "global", "self", "__core-js_shared__"].contains name

/-- A separate reference condition, not an ambient binding promise.
Reject writes through aliases as well as assignments of handed objects.
Keep missing bare identifier reads unanswered, even though typeof succeeds. -/
def without (base : World) (names : List String) : World :=
  let absent := fun name => optionalHost name && names.contains name
  { base with
    absentRootKeys := (names.filter optionalHost).map (fun name =>
      (.str name, "absent global prototype:" ++ name)) ++ base.absentRootKeys
    globalTypeof := fun name s =>
      if absent name then some (.ret (.str "undefined"), s) else base.globalTypeof name s
    hostRef := fun ref s =>
      match ref with
      | .binding name => if absent name then none else base.hostRef ref s
      | .property (.embedder "globalThis") key => if absent key then some (.undef, s) else base.hostRef ref s
      | _ => base.hostRef ref s
    hostIn := fun owner key s =>
      if owner == .embedder "globalThis" && absent key then some (false, s) else base.hostIn owner key s
    hostSet := fun owner key value s =>
      if owner == .embedder "globalThis" && absent key then none else base.hostSet owner key value s }

/-- In every host state, typeof observes absence without resolving a value.
No ordinary write, including a callable handle, can preserve a stale answer. -/
theorem absent_integrity (base : World) (names : List String) (name : String)
    (valid : optionalHost name = true) (mem : name ∈ names)
    (s : (without base names).σ) (value : HostWrite) :
    let w := without base names
    eligible name = false ∧
      w.hostRef (.binding name) s = none ∧
      w.globalTypeof name s = some (.ret (.str "undefined"), s) ∧
      w.observeRef (.property (.embedder "globalThis") name) s = some (.inl .undef, s) ∧
      w.hostIn (.embedder "globalThis") name s = some (false, s) ∧
      w.hostSet (.embedder "globalThis") name value s = none ∧
      (.str name, "absent global prototype:" ++ name) ∈ w.absentRootKeys := by
  have disjoint : eligible name = false := by
    simp [optionalHost] at valid
    exact valid.1
  simp [World.observeRef, without, disjoint, valid, mem]

/-- Startup specializes the reference world with the promised observations.
Even at that boundary a selected name is absent, not bound to undefined:
typeof can answer, an ordinary read cannot, and no write is admitted. -/
theorem specialized_absence {ps keys names compile name}
    (ok : compatible ps (keys ++ names) compile = true)
    (valid : optionalHost name = true) (mem : name ∈ names)
    (base : World) (s : (without (world base keys) names).σ)
    (classify : HostValue → Option String) (value : HostWrite) :
    let w := (HostPromise.premisesFor ps).specialize (without (world base keys) names)
    w.observeBindingType name classify s = some (.ret (.str "undefined"), s) ∧
      w.observeRef (.binding name) s = none ∧
      w.observeRef (.property (.embedder "globalThis") name) s = some (.inl .undef, s) ∧
      w.hostIn (.embedder "globalThis") name s = some (false, s) ∧
      w.hostSet (.embedder "globalThis") name value s = none ∧
      (.str name, "absent global prototype:" ++ name) ∈ w.absentRootKeys := by
  obtain ⟨_, bare, tag, property, missing, write, guard⟩ :=
    absent_integrity (world base keys) names name valid mem s value
  obtain ⟨_, prop, typeof⟩ := specialize_slot ok (List.mem_append_right keys mem)
    (without (world base keys) names) s
  simp only [compatible, Bool.and_eq_true, List.all_eq_true, Option.isNone_iff_eq_none] at ok
  have lookup := (ok.2 name (List.mem_append_right keys mem)).1.1
  refine ⟨?_, ?_, prop.trans property, missing, write, guard⟩
  · simp only [World.observeBindingType, typeof, tag]
    simp [HostPremises.specialize, lookup, bare]
  · simp [World.observeRef, HostPremises.specialize, lookup, bare]

theorem initial_absence (base : World) (keys : List String) (key : String)
    (valid : eligible key = true) (mem : key ∈ keys) :
    let w := world base keys
    w.observeRef (.property (.embedder "globalThis") key) w.init = some (.inr (.prim .undef), w.init) ∧
    w.hostIn (.embedder "globalThis") key w.init = some (false, w.init) := by
  have ne : key ≠ "globalThis" := by
    intro eq
    simp [eligible, eq] at valid
  simp [World.observeRef, world, owns, ne, valid, mem]

/-- Assignment creates an own property and subsequent Get returns the
actual handed handle, including after an earlier write to the same slot. -/
theorem handle_readback (base : World) (keys : List String) (key : String)
    (valid : eligible key = true) (mem : key ∈ keys)
    (s : (world base keys).σ) (handle : Nat) (callable : Bool) :
    let w := world base keys
    ∃ next, w.hostSet (.embedder "globalThis") key (.handle handle callable) s = some (.ret .undef, next) ∧
      w.observeRef (.property (.embedder "globalThis") key) next = some (.inr (.handle handle), next) ∧
      w.hostIn (.embedder "globalThis") key next = some (true, next) ∧
      w.hostRef (.binding key) next = none ∧
      w.globalTypeof key next = some (.ret (.str (if callable then "function" else "object")), next) := by
  have ne : key ≠ "globalThis" := by
    intro eq
    simp [eligible, eq] at valid
  simp [World.observeRef, world, owns, ne, valid, mem, store, HostWrite.value, slotTag, binding] <;> cases callable <;> rfl

end Debundle.Checker.FreshGlobal

end
