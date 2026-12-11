module

public import EsmSplit.CoreJS.Runtime

public section

/-! Calling the intrinsic Error with a string creates a fresh error with its
own message. Stack traces and other properties require separate observations. -/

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

def call (messages : Array JSString) (message : JSString) : Request × Array JSString :=
  (.done (.host s!"{instancePrefix}{messages.size}"), messages.push message)

def read (messages : Array JSString) (owner key : String) : Option WVal := do
  guard (key == "message")
  return .prim (.str (← messages[(← index? owner)]?))

end CoreJS.HostErrors

end
