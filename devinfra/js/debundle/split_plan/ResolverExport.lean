module

public import SplitPlan.ModulePath
public import SplitPlan.Plan
public import Lean.Data.Json

@[expose] public section

open Lean

namespace SplitPlan

namespace PlacementError

inductive Segment where
  | field (name : String)
  | index (position : Nat)
  | key (name : String)

def Segment.render (root : Bool) : Segment → String
  | .field name => if root then name else "." ++ name
  | .index i => s!"[{i}]"
  | .key name => s!"[{(Json.str name).compress}]"

end PlacementError

structure PlacementError where
  message : String
  path : List PlacementError.Segment := []

namespace PlacementError

def invalid (message : String) : Except PlacementError α := throw { message }

def lift (result : Except String α) : Except PlacementError α := result.mapError fun message => { message }

def withSegment (segment : Segment) (result : Except PlacementError α) : Except PlacementError α :=
  result.mapError fun error => { error with path := segment :: error.path }

def field (name : String) (result : Except PlacementError α) : Except PlacementError α :=
  withSegment (.field name) result

def index (i : Nat) (result : Except PlacementError α) : Except PlacementError α :=
  withSegment (.index i) result

def key (name : String) (result : Except PlacementError α) : Except PlacementError α :=
  withSegment (.key name) result

def display (error : PlacementError) : String :=
  match error.path with
  | [] => error.message
  | first :: rest => first.render true ++ String.join (rest.map (Segment.render false)) ++ ": " ++ error.message

def required (j : Json) (name : String) : Except PlacementError Json :=
  match j.getObjVal? name with
  | .ok value => pure value
  | .error _ => field name (invalid "missing required field")

end PlacementError

open PlacementError

/-- Fields shared by the resolver's ownership consumers. -/
structure ResolvedUnit where
  ordinal : Nat
  owner : Option String

structure ResolvedOwnership where
  chunk : String
  owners : List String
  units : Array ResolvedUnit

/-- Check ownership against the actual entry and source-unit census. -/
def resolvedOwnershipSpec (placement : ResolvedOwnership) (chunk entry : String) (unitCount : Nat) :
    Except PlacementError ModuleAssignment := do
  unless placement.chunk == chunk do
    field "chunk_id" (invalid "resolved placement chunk ID differs")
  let owners := placement.owners
  field "import_order" (PlacementError.lift (validateModulePaths owners))
  let order := owners.map (· ++ ".mjs")
  let names := entry :: order
  unless graphModuleName entry do PlacementError.lift (validateModulePaths [entry])
  unless names.Nodup do
    field "import_order" (invalid "duplicate module in resolved placement")
  let mut groups : Std.HashMap String (List Nat) := {}
  unless placement.units.size == unitCount do
    field "units" (invalid "resolved placement unit count differs from source")
  let allowed := Std.HashSet.ofList owners
  for (unit, i) in placement.units.zipIdx do
    unless unit.ordinal == i do
      field "units" <| index i <| field "ordinal" <| invalid "expected consecutive source-unit ordinals"
    let dest ← match unit.owner with
      | none => pure entry
      | some owner => do
        unless allowed.contains owner do
          field "units" <| index i <| field "owner" <| invalid s!"resolved owner {owner} absent from import priority"
        pure (owner ++ ".mjs")
    groups := groups.insert dest (i :: groups.getD dest [])
  unless order.all groups.contains do
    field "import_order" (invalid "resolved import priority includes an owner with no units")
  return { entry, modules := names.map fun name => (name, (groups.getD name []).reverse), order }

end SplitPlan

end
