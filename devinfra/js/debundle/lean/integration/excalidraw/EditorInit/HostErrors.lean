module

public import EsmSplit.CoreJS.Runtime

public section

/-! The editor startup replay models ordinary calls to the page's intrinsic
Error with a single string. Each call supplies a fresh identity and an own
message property. Reading a stack or inspecting another property requires
additional host semantics. -/

open CoreJS

namespace EditorInit.HostErrors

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

end EditorInit.HostErrors

end
