module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Object.assign for a modeled target and modeled or nullish sources. Each
source contributes one ordered snapshot of its own keys. Descriptors, reads,
and strict writes happen in key order, so getters and setters can affect
later keys or sources. The own-key request refuses symbol-bearing objects.
Boxing primitives and inspecting opaque sources or targets are unsupported. -/

namespace CoreJS.ObjectAssign

structure Copy where
  target : WVal
  remaining : List WVal

structure Properties extends Copy where
  source : WVal
  keys : List String

inductive Pending where
  | snapshot (copy : Copy) (source : WVal)
  | descriptor (copy : Properties) (key : String)
  | enumerable (copy : Properties) (key : String)
  | getValue (copy : Properties) (key : String)
  | written (copy : Properties)

abbrev Next := Request × Option Pending

def copySources (target : WVal) : List WVal → Next
  | [] => (.done target, none)
  | .prim .undef :: rest | .prim .null :: rest => copySources target rest
  | source@(.handle _) :: rest => (.keys source, some (.snapshot ⟨target, rest⟩ source))
  | _ => (.unknown "Object.assign needs a modeled source object", none)

def start : List WVal → Option Next
  | target@(.handle _) :: sources => some (copySources target sources)
  | _ => none

def propertyName (key : String) : WVal := .prim (.str key)

def copyProperties (copy : Properties) : Next :=
  match copy.keys with
  | [] => copySources copy.target copy.remaining
  | key :: rest =>
    (.prim .getOwnPropertyDescriptor [copy.source, propertyName key],
      some (.descriptor {copy with keys := rest} key))

def resume (pending : Pending) (reply : Told) : Next :=
  match pending, reply with
  | _, .threw value => (.throw value, none)
  | .snapshot copy source, .keys keys => copyProperties {toCopy := copy, source, keys}
  | .descriptor copy _, .value (.prim .undef) => copyProperties copy
  | .descriptor copy key, .value descriptor@(.handle _) =>
    (.get descriptor (propertyName "enumerable"), some (.enumerable copy key))
  | .descriptor .., .value _ => (.unknown "invalid own property descriptor", none)
  | .enumerable copy _, .value (.prim (.bool false)) => copyProperties copy
  | .enumerable copy key, .value (.prim (.bool true)) =>
    (.get copy.source (propertyName key), some (.getValue copy key))
  | .enumerable .., .value _ => (.unknown "invalid descriptor enumerability", none)
  | .getValue copy key, .value value =>
    (.set copy.target (propertyName key) value, some (.written copy))
  | .written copy, .value (.prim .undef) => copyProperties copy
  | .written _, .value _ => (.unknown "invalid Object.assign write acknowledgement", none)
  | _, _ => (.unknown "unexpected Object.assign observation", none)

end CoreJS.ObjectAssign

end
