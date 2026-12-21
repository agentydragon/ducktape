module

public import EsmSplit.CoreJS.Host.HostWriteFilter
public import Operations.Machine.Schedule
import EsmSplit.CoreJS.Fragment

public section

namespace EsmSplit.Approaches.Operations.Schedule

open CoreJS CoreJS.LinkedBehavior

private def captures (method : StableIntrinsic) (events : Array HostEvent) : Std.HashSet Nat := Id.run do
  let mut ids : Std.HashSet Nat := {}
  for event in events do
    let some read := event.capture | continue
    if read.receivers.contains method.binding.name && read.key.all (· == method.property.key) then
      ids := ids.insert event.unit.id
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
private def captureIntervals (ids : Std.HashSet Nat) (events : Array HostEvent) : List (Nat × Option Nat) := Id.run do
  let mut previous := none
  let mut atEntry := true
  let mut result := []
  for event in events do
    let u := event.unit
    unless transparentToCapture u.stmt do
      if !ids.contains u.id then
        let output := atEntry && entryOutput u.stmt
        atEntry := false
        if output then continue
      result := (u.id, previous) :: result
      if ids.contains u.id then previous := some u.id
  return result

private def crossed? (method : StableIntrinsic) (source candidate : Array HostEvent) : Option Nat := Id.run do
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
  let before := hostEvents source
  let after := hostEvents candidate
  return methods.filterMap fun method => do
    guard (!method.constant)
    return ⟨method, ← crossed? method before after⟩

end EsmSplit.Approaches.Operations.Schedule

end
