module

public import EsmSplit.CoreJS.World

@[expose] public section

namespace CoreJS

/-- A concrete conversation that reads the first supplied binding once, then finishes. Its private state changes. -/
def readOnceWorld : World where
  σ := Bool
  init := false
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun _ seen => (if seen then .done (.prim .undef) else .readVar 0, true)

end CoreJS

end
