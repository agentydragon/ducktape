module

public import EsmSplit.CoreJS.HostPremises
public import EsmSplit.CoreJS.Runtime.Host.Interaction

@[expose] public section

namespace CoreJS.NativeSource

/-- The pinned Node realm's observed result of
[Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
on the original %Object.prototype.hasOwnProperty%. This is an implementation
choice. No source is synthesized from a function's name. -/
def source : String := "function hasOwnProperty() { [native code] }"

def recognizes : Told → Bool
  | .host fn (.host receiver) [] false =>
    fn == IntrinsicName.functionPrototypeToString && receiver == IntrinsicName.objectHasOwnProperty
  | _ => false

/-- Only the explicitly selected reference realm has this observation.
Retain the existing dispatcher for all other calls and pending replies. -/
def world (base : World) : World :=
  { base with talk := fun msg s =>
      if recognizes msg then (.done (.prim (.str source)), s) else base.talk msg s }

theorem recognizes_iff (msg : Told) :
    recognizes msg = true ↔ msg = .host IntrinsicName.functionPrototypeToString
      (.host IntrinsicName.objectHasOwnProperty) [] false := by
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
theorem dispatch {base : World} {facts : HostPremises} {msg : Told} {s : base.σ}
    (changed : (facts.specialize (world base)).talk msg s ≠ (facts.specialize base).talk msg s) :
    msg = .host IntrinsicName.functionPrototypeToString (.host IntrinsicName.objectHasOwnProperty) [] false := by
  by_cases hit : recognizes msg = true
  · exact (recognizes_iff msg).mp hit
  · exact False.elim (changed (by simp [HostPremises.specialize, world, hit]))

/-- On the observed call the evaluator receives the exact primitive string.
The entire state including handed handles and any caller's pending frames
is unchanged, even when the caller installed other ambient observations. -/
theorem talk_frame {base : World} {facts : HostPremises} (s : State (facts.specialize (world base))) :
    talk (.host IntrinsicName.functionPrototypeToString (.host IntrinsicName.objectHasOwnProperty) [] false) s =
      .ok (.done (.prim (.str source))) s := by
  rfl

end CoreJS.NativeSource

end
