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
private def captures (method : StableIntrinsic) (units : List LinkedUnit) : Std.HashSet Nat := Id.run do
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

/-- An entry logger with primitive arguments supplies neither local code
nor an object to the host. Retain the deployment's throughout-initialization
premises for the method proof; this does not prove the logger pure or
guarantee that it returns. After any other effect the logger itself might
have been replaced by source code. -/
private def entryLog : Expr → Bool
  | .callMethod (.prim (.globalRef "console") []) (.str "log") args => args.all Expr.isLiteral
  | _ => false

private def entryOutput : Stmt → Bool
  | .expr (.unary .not (.call (.func (.mk _ .normal _ [] [.expr e] _)) [])) => entryLog e
  | .expr e => entryLog e
  | _ => false

/-- Record the preceding capture for each potentially effectful unit, including
captures themselves. An exchange inside one interval is left to the normal
checker. Crossing a capture in either direction changes at least one pair. -/
private def captureIntervals (ids : Std.HashSet Nat) (units : List LinkedUnit) : List (Nat × Option Nat) := Id.run do
  let mut previous := none
  let mut atEntry := true
  let mut result := []
  for u in units do
    unless transparentToCapture u.stmt do
      if !ids.contains u.id then
        let output := atEntry && entryOutput u.stmt
        atEntry := false
        if output then continue
      result := (u.id, previous) :: result
      if ids.contains u.id then previous := some u.id
  return result

private def crossed? (method : StableIntrinsic) (source candidate : List LinkedUnit) : Option Nat := Id.run do
  let ids := (captures method source).union (captures method candidate)
  if ids.isEmpty then return none
  let intervals := Std.HashMap.ofList (captureIntervals ids source)
  for (id, previous) in captureIntervals ids candidate do
    unless intervals[id]? == some previous do
      return some id
  return none

structure CaptureConflict where
  method : StableIntrinsic
  crossed : Nat

def CaptureConflict.read (c : CaptureConflict) : HostRef :=
  .property c.method.binding.identity.handle c.method.property.key

/-- Every writable method is checked independently. Include known methods
even when an explicit write has already removed the corresponding premise:
the refusal should still identify the displaced capture. -/
def captureConflicts (ps : List HostPromise) (source candidate : List LinkedUnit) :
    List CaptureConflict := Id.run do
  if source.map LinkedUnit.id == candidate.map LinkedUnit.id then return []
  let methods := (HostPromise.intrinsics (HostPromise.methodPromises ++ ps)).eraseDups
  return methods.filterMap fun method => do
    guard (!method.constant)
    return ⟨method, ← crossed? method source candidate⟩

end EsmSplit.Approaches.Operations.Schedule

end
