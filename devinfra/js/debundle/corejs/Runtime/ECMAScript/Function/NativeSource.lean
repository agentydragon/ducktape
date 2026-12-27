module

public import CoreJS.HostContract.Premises
public import CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import CoreJS.Runtime.ECMAScript.Object.Prototype
public import CoreJS.Runtime.ECMAScript.Premises
public import CoreJS.Runtime.HostCall.Interaction

@[expose] public section

namespace CoreJS.NativeSource

/-- [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
returns implementation-defined source for builtins. Each pinned Node
measurement is for one intrinsic. Never synthesize source from a name. -/
inductive Receiver where
  | hasOwnProperty
  | object
  | weakMap
  | map
  | set
  | defineProperty
  | create
  deriving DecidableEq

def Receiver.identity : Receiver → HostIdentity
  | .hasOwnProperty => IntrinsicName.objectHasOwnProperty
  | .object => IntrinsicName.object
  | .weakMap => CollectionKind.weakMap.identity
  | .map => CollectionKind.map.identity
  | .set => CollectionKind.set.identity
  | .defineProperty => Object.definePropertyHandle
  | .create => Object.createHandle

def Receiver.source : Receiver → String
  | .hasOwnProperty => "function hasOwnProperty() { [native code] }"
  | .object => "function Object() { [native code] }"
  | .weakMap => "function WeakMap() { [native code] }"
  | .map => "function Map() { [native code] }"
  | .set => "function Set() { [native code] }"
  | .defineProperty => "function defineProperty() { [native code] }"
  | .create => "function create() { [native code] }"

def recognizes (observed : Receiver) : Told → Bool
  | .host fn (.host receiver) [] false =>
    fn == IntrinsicName.functionPrototypeToString && receiver == observed.identity
  | _ => false

/-- Look up the original handle in this realm's observations. Reading
builtin source consults neither the function's name nor its tag. -/
def classify (observed : List Receiver) (msg : Told) : Option Receiver :=
  observed.find? fun r => recognizes r msg

/-- Observed calls return their measured primitive with no side effects.
Pass every other call and pending reply to the previous dispatcher. -/
def world (base : World) (observed : List Receiver) : World :=
  { base with talk := fun msg s =>
      match classify observed msg with
      | some r => (.done (.prim (.str r.source)), s)
      | none => base.talk msg s }

/-- Attach the measured own descriptor presence and direct prototype link
only to the named ordinary object. Preserve any independent builtin fact. -/
def withFunctionTag (base : World) (receiver : HostIdentity) (own : Bool) (builtin : Bool := false) : World :=
  { base with hostObject := fun name =>
      (base.hostObject name).map fun obj =>
        if name == receiver && obj.identity == name && !obj.htmlDda then
          { obj with ownFunctionTag := some own, builtinFunctionTag := obj.builtinFunctionTag || builtin }
        else obj }

/-- Installing the observation never creates a host object or reclassifies an alias. -/
theorem withFunctionTag_changed {base : World} {name receiver : HostIdentity} {own builtin : Bool}
    (changed : (withFunctionTag base receiver own builtin).hostObject name ≠ base.hostObject name) :
    name = receiver ∧ ∃ obj, base.hostObject name = some obj ∧
      obj.identity = name ∧ obj.htmlDda = false ∧
      (withFunctionTag base receiver own builtin).hostObject name =
        some { obj with ownFunctionTag := some own, builtinFunctionTag := obj.builtinFunctionTag || builtin } := by
  cases found : base.hostObject name with
  | none => simp [withFunctionTag, found] at changed
  | some obj =>
    simp only [withFunctionTag, found, Option.map_some] at changed
    split at changed
    · rename_i h
      have checks := h
      simp only [Bool.and_eq_true, beq_iff_eq, Bool.not_eq_true'] at checks
      exact ⟨checks.1.1, obj, rfl, checks.1.2, checks.2, by simp only [withFunctionTag, found, Option.map_some, h, ↓reduceIte]⟩
    · exact False.elim (changed rfl)

/-- The existing WeakMap profile records absence on the constructor itself. -/
def withWeakMapTag (base : World) (builtin : Bool := false) : World :=
  withFunctionTag base CollectionKind.weakMap.identity false builtin

theorem withWeakMapTag_changed {base : World} {name : HostIdentity} {builtin : Bool}
    (changed : (withWeakMapTag base builtin).hostObject name ≠ base.hostObject name) :
    name = CollectionKind.weakMap.identity ∧ ∃ obj, base.hostObject name = some obj ∧
      obj.identity = name ∧ obj.htmlDda = false ∧
      (withWeakMapTag base builtin).hostObject name =
        some { obj with ownFunctionTag := some false, builtinFunctionTag := obj.builtinFunctionTag || builtin } :=
  withFunctionTag_changed (receiver := CollectionKind.weakMap.identity) (own := false) (builtin := builtin) changed

/-- In the observed realm the original Object.prototype.toString has no
own "call" and inherits directly from Function.prototype. The evaluator
separately checks the current data property on that prototype. -/
def withToStringCall (base : World) : World :=
  { base with
    hostRef := fun ref s =>
      if ref = HostPremises.objectToStringCall.1 then some (HostPremises.objectToStringCall.2, s)
      else base.hostRef ref s }

/-- Even after resolving ambient promises, any new answer has exactly
the measured receiver, key and method and preserves the host state. -/
theorem withToStringCall_changed {base : World} {facts : HostPremises} {ref : HostRef} {s : HostPremises.Realm base.σ}
    (changed : (facts.startupWorld (withToStringCall base)).hostRef ref s ≠
      (facts.startupWorld base).hostRef ref s) :
    ref = .property Object.prototypeToStringHandle "call" ∧
      (facts.startupWorld (withToStringCall base)).hostRef ref s =
        some (.identity IntrinsicName.functionCall, s) := by
  by_cases hit : ref = HostPremises.objectToStringCall.1
  · subst ref
    cases written : s.writes.lookup (HostPremises.location base HostPremises.objectToStringCall.1) with
    | some v => exact False.elim (changed (by
        simp [HostPremises.startupWorld, withToStringCall, HostPremises.location, HostPremises.canonical] at written ⊢
        simp [written]))
    | none =>
      cases found : facts.refs.lookup HostPremises.objectToStringCall.1 with
      | some value => exact False.elim (changed (by
          simp [HostPremises.startupWorld, found, withToStringCall, HostPremises.location, HostPremises.canonical]))
      | none =>
        refine ⟨rfl, ?_⟩
        have same : HostPremises.location (withToStringCall base) = HostPremises.location base := rfl
        simp only [HostPremises.startupWorld, same, written, found]
        rfl
  · have same : HostPremises.location (withToStringCall base) = HostPremises.location base := rfl
    apply False.elim
    apply changed
    simp only [HostPremises.startupWorld, same]
    simp [withToStringCall, hit]

theorem recognizes_iff (observed : Receiver) (msg : Told) :
    recognizes observed msg = true ↔ msg = .host IntrinsicName.functionPrototypeToString
      (.host observed.identity) [] false := by
  unfold recognizes
  split
  · simp
  · rename_i different
    simp only [Bool.false_eq_true, false_iff]
    rintro rfl
    exact different _ _ rfl

theorem Receiver.identity_injective {a b : Receiver} (same : a.identity = b.identity) : a = b := by
  cases a <;> cases b <;> first | rfl | exact absurd same (by decide)

/-- The same request cannot select two different measurements, even if
the observations are reordered. Each receiver has a distinct intrinsic handle. -/
theorem classify_iff (observed : List Receiver) (msg : Told) (r : Receiver) :
    classify observed msg = some r ↔ r ∈ observed ∧
      msg = .host IntrinsicName.functionPrototypeToString (.host r.identity) [] false := by
  unfold classify
  induction observed with
  | nil => simp
  | cons first rest ih =>
    rw [List.find?_cons, List.mem_cons]
    by_cases hit : recognizes first msg = true
    · have request := (recognizes_iff first msg).mp hit
      simp only [hit, Option.some.injEq]
      constructor
      · rintro rfl
        exact ⟨Or.inl rfl, request⟩
      · intro ⟨_, other⟩
        have same := request.symm.trans other
        simp only [Told.host.injEq, WVal.host.injEq, true_and, and_true] at same
        exact Receiver.identity_injective same
    · simp only [hit, ih]
      constructor
      · exact fun ⟨mem, request⟩ => ⟨Or.inr mem, request⟩
      · rintro ⟨rfl | mem, request⟩
        · exact False.elim (hit ((recognizes_iff _ _).mpr request))
        · exact ⟨mem, request⟩

/-- A change to a host reply after specializing the ambient read promises
requires a measured receiver, the original method and an ordinary call
with zero arguments. No program handle or reentrant reply is intercepted. -/
theorem dispatch {observed : List Receiver} {base : World} {facts : HostPremises} {msg : Told} {s : HostPremises.Realm base.σ}
    (changed : (facts.startupWorld (world base observed)).talk msg s ≠ (facts.startupWorld base).talk msg s) :
    ∃ r ∈ observed, msg = .host IntrinsicName.functionPrototypeToString (.host r.identity) [] false := by
  cases hit : classify observed msg with
  | some r => exact ⟨r, (classify_iff observed msg r).mp hit⟩
  | none => exact False.elim (changed (by simp [HostPremises.startupWorld, world, hit]))

/-- On the observed call the evaluator receives the exact primitive string.
The entire state including handed handles and any caller's pending frames
is unchanged, even when the caller installed other ambient observations. -/
theorem talk_frame {observed : List Receiver} {r : Receiver} {base : World} {facts : HostPremises}
    (measured : r ∈ observed) (s : State (facts.startupWorld (world base observed))) :
    talk (.host IntrinsicName.functionPrototypeToString (.host r.identity) [] false) s =
      .ok (.done (.prim (.str r.source))) s := by
  have hit := (classify_iff observed _ r).mpr ⟨measured, rfl⟩
  rw [talk_apply]
  simp only [HostPremises.startupWorld, world, hit]
  rfl

end CoreJS.NativeSource

end
