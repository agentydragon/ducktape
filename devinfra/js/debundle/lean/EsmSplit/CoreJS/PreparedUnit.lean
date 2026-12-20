module

public import EsmSplit.CoreJS.Footprint.HeapGraph
public import EsmSplit.CoreJS.Modules.ProgramLink

public section

namespace CoreJS.LinkedBehavior

/-- The schedule reuses this exact capture for every pivot crossing the unit.
A unit never crossed by an allocating pivot need not resolve its free names.
The original unit (including its full scope) still runs in the certificate. -/
structure PreparedUnit where
  unit : LinkedUnit
  nodes : Thunk (List HeapNode)
  exactNodes : ∀ n, n ∈ nodes.get ↔ n ∈ (unit.env.capture unit.stmt.free).nodes

@[expose] def PreparedUnit.ofUnit (u : LinkedUnit) : PreparedUnit :=
  ⟨u, Thunk.mk (fun _ => (u.env.capture u.stmt.free).nodes), fun _ => Iff.rfl⟩

end CoreJS.LinkedBehavior
