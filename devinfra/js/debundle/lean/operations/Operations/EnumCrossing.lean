module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

namespace EsmSplit.Approaches.Operations.EnumCrossing

open CoreJS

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

end EsmSplit.Approaches.Operations.EnumCrossing

end
