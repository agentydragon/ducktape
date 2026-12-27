module

public import CoreJS.State.World
public import Lean.Data.Json

public def CoreJS.ResourceLimit.toJson (bound : CoreJS.ResourceLimit) : Lean.Json :=
  Lean.Json.mkObj <|
    [("operation", .str bound.operation.label), ("limit", Lean.toJson bound.limit)] ++
      bound.requested.toList.map fun n => ("requested", Lean.toJson n)
