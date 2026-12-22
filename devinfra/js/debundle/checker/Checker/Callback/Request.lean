module

public import Checker.Graph

open Debundle.Request

@[expose] public section

namespace Debundle.Checker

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

end Debundle.Checker

end
