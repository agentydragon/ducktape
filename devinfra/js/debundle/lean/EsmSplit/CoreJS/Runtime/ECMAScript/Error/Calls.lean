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

private def allocate (messages : Array JSString) (message : JSString) : Request × Array JSString :=
  (.done (.host s!"{instancePrefix}{messages.size}"), messages.push message)

/-- Support only message forms that need no JavaScript coercion. Omitted and
`undefined` messages use the inherited empty message; all other values and
`options` remain unknown until their semantics are modeled. -/
def create (messages : Array JSString) (args : List WVal) : Option (Request × Array JSString) := do
  let message ← match args with
    | [] | [.prim .undef] => some ("" : JSString)
    | [.prim (.str message)] => some message
    | _ => none
  return allocate messages message

def read (messages : Array JSString) (owner key : String) : Option WVal := do
  guard (key == "message")
  return .prim (.str (← messages[(← index? owner)]?))

end CoreJS.HostErrors

end
