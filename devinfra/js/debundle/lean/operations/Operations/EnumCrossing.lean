module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

namespace EsmSplit.Approaches.Operations.EnumCrossing

open CoreJS CoreJS.LinkedBehavior

def promises (keys : List String) : List HostPromise :=
  keys.map HostPromise.objectPrototypeOwnAbsent ++ [HostPromise.ecmascript]

/-- Keep the ECMAScript operations (including defineProperty) and enforce
every promised absence on the root. Window provides a normal startup sample,
but console is not among the stable reads these promises require. -/
def world (keys : List String) : World :=
  HostPremises.ecmascript.specialize {ECMAScriptStartup.world with
    absentRootKeys := keys.map fun k => (.str k, (HostPromise.objectPrototypeOwnAbsent k).id)}

theorem admitted (keys : List String) : HostPromise.Worlds (promises keys) (world keys) := by
  intro p hp
  rcases List.mem_append.mp hp with h | h
  · obtain ⟨k, hk, rfl⟩ := List.mem_map.mp h
    exact List.mem_map_of_mem (f := fun k => (PropertyKey.str k, (HostPromise.objectPrototypeOwnAbsent k).id)) hk
  · obtain rfl := List.mem_singleton.mp h
    exact HostPremises.satisfied_specialize _ _

/-- Both observations must come from an actual stop at the named ambient read.
Do not identify an uninitialized cell, a missing export or fuel with undefined. -/
def stoppedBinding {w : World} (name : String) (cell : Addr) : Res w Unit → Option Bool
  | .unknown (.unansweredHostRef (.binding key)) s =>
    if key == name then
      match (s.cellAt cell).bind (·.value) with
      | some .undef => some false
      | some (.obj _) => some true
      | _ => none
    else none
  | _ => none

theorem notAllOutcomes {ps : List HostPromise} {w : World} {a b : Program}
    {display : Display} {fuel : Nat} {name : String} {cell : Addr}
    (hw : HostPromise.Worlds ps w)
    (before : stoppedBinding name cell (runProgram w display fuel a) = some false)
    (after : stoppedBinding name cell (runProgram w display fuel b) = some true) :
    ¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds ps) a b := by
  intro eq
  rw [eq w hw display fuel, after] at before
  contradiction

/-- A failed search makes no claim. Success refutes the full schedule
equivalence, independently of which exchanges the producer can prove. -/
def refute? (keys : List String) (a b : Program) (exportName : String) (fuel : Nat) :
    Option (PLift (¬ ScheduleEquivalent .allOutcomes (HostPromise.Worlds (promises keys)) a b)) := do
  let w := world keys
  let cell ← (← exports w a).lookup exportName
  guard ((← exports w b).lookup exportName == some cell)
  if before : stoppedBinding "console" cell (runProgram w [] fuel a) = some false then
    if after : stoppedBinding "console" cell (runProgram w [] fuel b) = some true then
      return ⟨notAllOutcomes (admitted keys) before after⟩
  none

end EsmSplit.Approaches.Operations.EnumCrossing

end
