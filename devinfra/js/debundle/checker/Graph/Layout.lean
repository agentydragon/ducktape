module

public import Checker.Graph.UnitIdentity

public section

open Debundle.Checker

namespace Debundle.Request

structure MoveOperation where
  source : String
  target : String
  units : List FileUnitOrdinal
  importOrder : List String
  deriving Repr, DecidableEq

structure RenameOperation where
  /-- A current module whose units include the binding's declaration. -/
  module : String
  /-- The binding's current display name. -/
  binding : String
  to : String
  deriving Repr, DecidableEq

/-- The ordered import requests declared for one existing module. -/
structure ModuleImports where
  module : String
  requests : List String
  deriving Repr, DecidableEq

/-- A single placement. Each move declares the imports of its new owner;
the other rows declare the final imports of the original chunks. -/
structure Layout where
  moves : List MoveOperation
  imports : List ModuleImports

end Debundle.Request

end
