module

public import EsmSplit.CoreJS.HostPremises
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

namespace CoreJS.NativeSource

/-- [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
returns implementation-defined source for builtins. Each pinned Node
measurement is for one intrinsic. Never synthesize source from a name. -/
inductive Receiver where
  | hasOwnProperty
  | weakMap

def Receiver.identity : Receiver → String
  | .hasOwnProperty => IntrinsicName.objectHasOwnProperty
  | .weakMap => CollectionKind.weakMap.identity

def Receiver.source : Receiver → String
  | .hasOwnProperty => "function hasOwnProperty() { [native code] }"
  | .weakMap => "function WeakMap() { [native code] }"

def recognizes (observed : Receiver) : Told → Bool
  | .host fn (.host receiver) [] false =>
    fn == IntrinsicName.functionPrototypeToString && receiver == observed.identity
  | _ => false

/-- Each observation changes at most one request. All other calls and
pending replies pass to the previous dispatcher, including earlier observations. -/
def world (base : World) (observed : Receiver) : World :=
  { base with talk := fun msg s =>
      if recognizes observed msg then (.done (.prim (.str observed.source)), s) else base.talk msg s }

/-- Attach the measured own descriptor presence and direct prototype link
only to the named ordinary object. Preserve any independent builtin fact. -/
def withFunctionTag (base : World) (receiver : String) (own : Bool) (builtin : Bool := false) : World :=
  { base with hostObject := fun name =>
      (base.hostObject name).map fun obj =>
        if name == receiver && obj.identity == name && !obj.htmlDda then
          { obj with ownFunctionTag := some own, builtinFunctionTag := obj.builtinFunctionTag || builtin }
        else obj }

/-- Installing the observation never creates a host object or reclassifies an alias. -/
theorem withFunctionTag_changed {base : World} {name receiver : String} {own builtin : Bool}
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

theorem withWeakMapTag_changed {base : World} {name : String} {builtin : Bool}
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
      if ref = .property Object.prototypeToStringHandle "call" then some (.identity IntrinsicName.functionCall, s)
      else base.hostRef ref s }

/-- Even after resolving ambient promises, any new answer has exactly
the measured receiver, key and method and preserves the host state. -/
theorem withToStringCall_changed {base : World} {facts : HostPremises} {ref : HostRef} {s : base.σ}
    (changed : (facts.specialize (withToStringCall base)).hostRef ref s ≠
      (facts.specialize base).hostRef ref s) :
    ref = .property Object.prototypeToStringHandle "call" ∧
      (facts.specialize (withToStringCall base)).hostRef ref s =
        some (.identity IntrinsicName.functionCall, s) := by
  cases found : facts.refs.lookup ref with
  | some value =>
    apply False.elim
    apply changed
    simp only [HostPremises.specialize, found]
    rfl
  | none =>
    by_cases hit : ref = .property Object.prototypeToStringHandle "call"
    · subst ref
      simp [HostPremises.specialize, found, withToStringCall]
    · exact False.elim (changed (by simp [HostPremises.specialize, found, withToStringCall, hit]))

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

/-- A change to a host reply after specializing the ambient read promises
requires both original identities, an ordinary call and zero arguments.
In particular no constructor, program handle or reentrant reply is intercepted. -/
theorem dispatch {observed : Receiver} {base : World} {facts : HostPremises} {msg : Told} {s : base.σ}
    (changed : (facts.specialize (world base observed)).talk msg s ≠ (facts.specialize base).talk msg s) :
    msg = .host IntrinsicName.functionPrototypeToString (.host observed.identity) [] false := by
  by_cases hit : recognizes observed msg = true
  · exact (recognizes_iff observed msg).mp hit
  · exact False.elim (changed (by simp [HostPremises.specialize, world, hit]))

/-- On the observed call the evaluator receives the exact primitive string.
The entire state including handed handles and any caller's pending frames
is unchanged, even when the caller installed other ambient observations. -/
theorem talk_frame {observed : Receiver} {base : World} {facts : HostPremises}
    (s : State (facts.specialize (world base observed))) :
    talk (.host IntrinsicName.functionPrototypeToString (.host observed.identity) [] false) s =
      .ok (.done (.prim (.str observed.source))) s := by
  cases observed <;> rfl

end CoreJS.NativeSource

end
