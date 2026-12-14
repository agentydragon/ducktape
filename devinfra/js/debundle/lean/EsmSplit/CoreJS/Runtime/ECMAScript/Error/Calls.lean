module

public import EsmSplit.CoreJS.Runtime

public section

/-! Calling or constructing the intrinsic Error with a string creates a fresh
error. Stack traces and other properties require separate observations. -/

open CoreJS

namespace CoreJS.HostErrors

private def instancePrefix := "Error instance "

private def index? (name : String) : Option Nat := do
  let digits ← name.dropPrefix? instancePrefix
  let index ← digits.toString.toNat?
  guard (toString index == digits.toString)
  return index

def identity? (name : String) : Option HostObjectIdentity := do
  let _ ← index? name
  return { identity := name }

def lookup (instances : Array ErrorInstance) (owner : String) : Option ErrorInstance := do
  instances[(← index? owner)]?

/-- Support only message forms that need no JavaScript coercion. Omitted and
`undefined` messages leave lookup to the prototype; all other values and
`options` remain unknown until their semantics are modeled. -/
def create (instances : Array ErrorInstance) (args : List WVal) : Option (Request × Array ErrorInstance) := do
  let message ← match args with
    | [] | [.prim .undef] => some none
    | [.prim (.str message)] => some (some message)
    | _ => none
  return (.done (.host s!"{instancePrefix}{instances.size}"), instances.push ⟨message⟩)

end CoreJS.HostErrors

end
