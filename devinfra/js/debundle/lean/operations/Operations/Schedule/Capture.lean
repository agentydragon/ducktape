module

public import EsmSplit.CoreJS.Host.HostPromise
public import Operations.Machine.Schedule
import EsmSplit.CoreJS.Fragment

public section

namespace EsmSplit.Approaches.Operations.Schedule

open CoreJS CoreJS.LinkedBehavior

/-- Follow copies by linked cell across module boundaries. Keep may-alias
facts through opaque calls and assignments. A computed key can select the
same writable property even when the literal matcher cannot resolve it. -/
private def captures (units : List LinkedUnit) : Std.HashSet Nat := Id.run do
  let method := StableIntrinsic.objectDefineProperty
  let mut aliases : Std.HashSet Addr := {}
  let mut ids : Std.HashSet Nat := {}
  for u in units do
    let .decl _ name rhs := u.stmt | continue
    let receiver (e : Expr) := match e with
      | .prim (.globalRef bindingName) [] => bindingName == method.binding.name
      | .var localName => (u.env.vars.lookup localName).any aliases.contains
      | _ => false
    if receiver rhs then
      if let some cell := u.env.vars.lookup name then aliases := aliases.insert cell
    if let .get base key := rhs then
      if receiver base then
        if let .str literal := key then
          unless literal == (method.property.key : JSString) do continue
        ids := ids.insert u.id
  return ids

/-- An inert unit, literal initializer or closure creation cannot replace a
realm method or invoke a setter. Do not extend this to arbitrary computed
keys or property reads: their coercions and getters can run supplied code. -/
private def transparentToCapture (stmt : CoreJS.Stmt) : Bool :=
  stmt.inert || match stmt with
    | .decl _ _ e => e.isLiteral || (e matches .func _)
    | _ => false

/-- Record the preceding capture for each potentially effectful unit, including
captures themselves. An exchange inside one interval is left to the normal
checker. Crossing a capture in either direction changes at least one pair. -/
private def captureIntervals (ids : Std.HashSet Nat) (units : List LinkedUnit) : List (Nat × Option Nat) := Id.run do
  let mut previous := none
  let mut result := []
  for u in units do
    unless transparentToCapture u.stmt do
      result := (u.id, previous) :: result
      if ids.contains u.id then previous := some u.id
  return result

def captureConflict? (source candidate : List LinkedUnit) : Option Nat := Id.run do
  let ids := (captures source).union (captures candidate)
  if ids.isEmpty then return none
  let intervals := Std.HashMap.ofList (captureIntervals ids source)
  for (id, previous) in captureIntervals ids candidate do
    unless intervals[id]? == some previous do
      return some id
  return none

end EsmSplit.Approaches.Operations.Schedule

end
