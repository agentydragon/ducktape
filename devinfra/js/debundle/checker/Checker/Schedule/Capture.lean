module

public import EsmSplit.CoreJS.Host.HostWriteFilter
public import Checker.Machine.Schedule
import EsmSplit.CoreJS.Fragment

public section

namespace Debundle.Checker.Schedule

open CoreJS CoreJS.LinkedBehavior

/-- Capture checks are the sparse part of a linked schedule: most units have
no property capture at all. Keep just those rows once, rather than rescanning
every ordinary event for every stable intrinsic. -/
private structure CaptureEvent where
  unit : LinkedUnit
  access : PropertyAccess

private def captureEvents (events : Array HostEvent) : Array CaptureEvent :=
  events.filterMap fun event => event.capture.map fun access => ⟨event.unit, access⟩

private def capturesFrom (method : StableIntrinsic) (events : Array CaptureEvent) : Std.HashSet Nat := Id.run do
  let mut ids : Std.HashSet Nat := {}
  for event in events do
    if event.access.receivers.contains method.binding.name &&
        event.access.key.all (· == method.property.key) then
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

private def displaced (ids : Std.HashSet Nat) (source candidate : Array HostEvent) : Bool := Id.run do
  if ids.isEmpty then return false
  let intervals := Std.HashMap.ofList (captureIntervals ids source)
  for (id, previous) in captureIntervals ids candidate do
    unless intervals[id]? == some previous do
      return true
  return false

/-- A move changes the effects between the entry and some read of the method. -/
structure CaptureConflict where
  method : StableIntrinsic
  /-- Every unit that reads the method, in place or displaced. -/
  readers : Std.HashSet Nat

def CaptureConflict.read (c : CaptureConflict) : HostRef :=
  .property c.method.binding.identity.handle c.method.property.key

/-- Every writable method is checked independently. Include known methods
even when an explicit write has already removed the corresponding premise,
so that a refusal of the same exchange can name it. -/
def captureConflicts (ps : List HostPromise) (source candidate : List LinkedUnit) :
    List CaptureConflict := Id.run do
  if source.map LinkedUnit.id == candidate.map LinkedUnit.id then return []
  let methods := (HostPromise.intrinsics (HostPromise.methodPromises ++ ps)).eraseDups
  let before := hostEvents source
  let after := hostEvents candidate
  let beforeCaptures := captureEvents before
  let afterCaptures := captureEvents after
  return methods.filterMap fun method => do
    guard (!method.constant)
    let readers := (capturesFrom method beforeCaptures).union (capturesFrom method afterCaptures)
    guard (displaced readers before after)
    return ⟨method, readers⟩

end Debundle.Checker.Schedule

end
