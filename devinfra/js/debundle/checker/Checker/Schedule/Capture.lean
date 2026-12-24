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

/-- The global an expression reads before it does anything else. -/
private def firstGlobal? : Expr → Option String
  | .prim (.globalRef name) [] | .host name => some name
  | .get e _ | .callMethod e _ _ | .chain e _ _ | .call e _ | .new e _
  | .unary _ e | .binary _ e _ | .logical _ e _ | .cond e _ _ | .seq e _
  | .spreadArg e | .derived _ _ e _ _ | .arr (e :: _) => firstGlobal? e
  | _ => none

/-- Two units whose first action asks the host. A host can answer according
to which one asks first, so no proof can cover their exchange. -/
structure HostOrderConflict where
  earlier : Nat × String
  later : Nat × String

/-- The adjacent pair that stopped a proof can be incidental: it depends on
how the remaining units are lined up. Look for a unit that one side of the
pair really cannot cross. Globals fixed by a promise do not count. This only
explains a refusal; finding nothing proves nothing. -/
def hostOrderConflict? (ps : List HostPromise) (source candidate : List LinkedUnit)
    (earlier later : Nat) : Option HostOrderConflict := do
  let refs := (HostPromise.premisesFor ps).refs
  let reads (u : LinkedUnit) : Option (Nat × String) := do
    let name ← match u.stmt with
      | .expr e | .decl _ _ e => firstGlobal? e
      | _ => none
    guard (refs.lookup (.binding name)).isNone
    return (u.id, name)
  let before := source.map LinkedUnit.id
  let position : Std.HashMap Nat Nat := .ofList (candidate.zipIdx.map fun (u, i) => (u.id, i))
  let at? (id : Nat) := do
    let i ← before.findIdx? (· == id)
    return (i, ← position[id]?, ← reads (← source[i]?))
  let crossing : Option HostOrderConflict := do
    let (i, moved, read) ← at? later
    let found ← (source.take i).findSome? fun u => do
      guard ((← position[u.id]?) > moved)
      reads u
    return ⟨found, read⟩
  crossing <|> do
    let (i, moved, read) ← at? earlier
    let found ← (source.drop (i+1)).findSome? fun u => do
      guard ((← position[u.id]?) < moved)
      reads u
    return ⟨read, found⟩

end Debundle.Checker.Schedule

end
