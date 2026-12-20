module

public import Operations.Graph

@[expose] public section

namespace EsmSplit.Approaches.Operations

/-- The request lists stay attached to the accepted move. In particular an
empty target list is a declaration, not permission to infer its imports. -/
structure CallbackRequest where
  move : MoveOperation
  imports : List (String × List String)
  rename : RenameOperation
  targetDeclared : (move.importOrder matches .declared _) = true
  sourceDeclared : (imports.lookup move.source).isSome = true

def CallbackRequest.operations (r : CallbackRequest) : List Operation :=
  [.batch [r.move] r.imports .checked, .rename r.rename]

end EsmSplit.Approaches.Operations

end
