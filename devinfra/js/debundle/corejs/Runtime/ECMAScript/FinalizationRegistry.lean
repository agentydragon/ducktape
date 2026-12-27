module

public import CoreJS.State.World

@[expose] public section

/-! The synchronous FinalizationRegistry constructor retains a cleanup callback.
Registration, garbage collection, and cleanup delivery are outside the model. -/

namespace CoreJS.FinalizationRegistry

structure State where
  callbacks : Array WVal := #[]

def isIdentity (name : HostIdentity) : Bool := name matches .finalizationRegistry _

def State.ref (s : State) (owner : HostIdentity) (key : String) : Option HostValue := do
  guard (key == "finalizeAllImmediately" &&
    (List.range s.callbacks.size).any (fun n => owner == .finalizationRegistry n))
  return .undef

def start (message : Told) : Option (Request × WVal) :=
  match message with
  | .host IntrinsicName.finalizationRegistry (.host IntrinsicName.finalizationRegistry) args true =>
    let callback := args.headD (.prim .undef)
    some (.prim .valueTypeof [callback], callback)
  | _ => none

def resume (callback value : WVal) (s : State) : Request × State :=
  match value with
  | .prim (.str "function") =>
    (.done (.host (.finalizationRegistry s.callbacks.size)), {s with callbacks := s.callbacks.push callback})
  | _ => (.throw (.error .type "FinalizationRegistry callback is not a function"), s)

end CoreJS.FinalizationRegistry

end
