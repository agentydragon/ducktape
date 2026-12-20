module

public section

namespace EsmSplit.Approaches.Operations

/-- How a move's target orders its static imports (README § Import order). -/
inductive ImportOrder where
  /-- Checked once, when the target is created: exactly its dependencies, in order. -/
  | exact (order : List String)
  /-- The target's declared import list, part of the layout: kept with the module and checked
  after every graph operation (`GraphPart.declared`). Entries it does not read are bare imports. -/
  | declared (order : List String)
  deriving Repr, DecidableEq

def ImportOrder.order : ImportOrder → List String
  | .exact order | .declared order => order

structure MoveOperation where
  source : String
  target : String
  units : List Nat
  importOrder : ImportOrder := .exact []
  deriving Repr, DecidableEq

structure RenameOperation where
  /-- A current module whose units include the binding's declaration. -/
  module : String
  /-- The binding's current display name. -/
  binding : String
  to : String
  deriving Repr, DecidableEq

/-- A normal batch may exchange units when the checker proves the exchange.
A batch requesting the current order requires declared edges
and also checks the exact startup sequence against the preceding layout. -/
inductive BatchOrder where
  | checked
  | preserve
  deriving DecidableEq

/-- One entry of an operation log. A batch applies its moves, in order, as one
checked transition: only the layout after its last move is checked. Its
`imports` declare the import lists of modules that exist before it
(`GraphPart.declared`); a move declares its new target's list (`ImportOrder.declared`). -/
inductive Operation where
  | move (m : MoveOperation)
  | rename (r : RenameOperation)
  | batch (moves : List MoveOperation) (imports : List (String × List String)) (order : BatchOrder := .checked)

/-- The current modules an operation names, in order. -/
def Operation.modules : Operation → List String
  | .move m => [m.source]
  | .rename r => [r.module]
  | .batch moves _ _ => moves.map (·.source)

/-- The modules an operation creates. -/
def Operation.targets : Operation → List String
  | .move m => [m.target]
  | .rename _ => []
  | .batch moves _ _ => moves.map (·.target)

/-- The moves an operation makes. -/
@[expose]
def Operation.moveOps : Operation → List MoveOperation
  | .move m => [m]
  | .batch moves _ _ => moves
  | .rename _ => []

end EsmSplit.Approaches.Operations

end
