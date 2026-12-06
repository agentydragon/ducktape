import EsmSplit.ModulePath
import EsmSplit.Plan
import Lean.Data.Json

open Lean

namespace EsmSplit

namespace PlacementError

/-- Prefix a child error with a JSON path segment. -/
def withSegment (segment : String) (result : Except String α) : Except String α :=
  result.mapError fun why => segment ++ (if why.startsWith "." || why.startsWith "[" then "" else ": ") ++ why

def field (name : String) (result : Except String α) : Except String α := withSegment ("." ++ name) result
def index (i : Nat) (result : Except String α) : Except String α := withSegment s!"[{i}]" result
def key (name : String) (result : Except String α) : Except String α := withSegment s!"[{(Json.str name).compress}]" result

/-- Remove the leading field separator when displaying a path at the root. -/
def display (why : String) : String := if why.startsWith "." then (why.drop 1).toString else why

def required (j : Json) (name : String) : Except String Json :=
  field name ((j.getObjVal? name).mapError fun _ => "missing required field")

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

/-- Decode the ownership fields. A caller must remove fields it consumes itself. -/
def decodeResolvedOwnership (j : Json) : Except String ResolvedOwnership := do
  let fields ← j.getObj?
  for (name, _) in fields.toList do
    unless ["chunk_id", "source_sha256", "import_order", "units"].contains name do
      key name (throw "unexpected resolved placement field")
  let units ← field "units" do
    let rows ← (← j.getObjVal? "units").getArr?
    rows.mapIdxM fun i unit => index i do
      let _ ← unit.getObj?
      let ordinal ← field "ordinal" ((← required unit "ordinal").getNat?.mapError fun _ => "expected a natural number")
      let owner ← required unit "owner"
      let owner ← if owner == .null then pure none else field "owner" do
        some <$> (owner.getStr?.mapError fun _ => "expected a string or null")
      return { ordinal, owner }
  let chunk ← field "chunk_id" ((← required j "chunk_id").getStr?.mapError fun _ => "expected a string")
  let owners ← field "import_order" do
    let rows ← (← j.getObjVal? "import_order").getArr?
    rows.toList.zipIdx.mapM fun (owner, i) => index i (owner.getStr?.mapError fun _ => "expected a string")
  return { chunk, owners, units }

/-- Check ownership against the actual entry and source-unit census. -/
def resolvedOwnershipSpec (placement : ResolvedOwnership) (chunk entry : String) (unitCount : Nat) : Except String Spec := do
  unless placement.chunk == chunk do
    field "chunk_id" (throw "resolved placement chunk ID differs")
  let owners := placement.owners
  field "import_order" (validateModulePaths owners)
  let order := owners.map (· ++ ".mjs")
  let names := entry :: order
  validateModulePaths names
  unless names.Nodup do
    field "import_order" (throw "duplicate module in resolved placement")
  let mut groups : Std.HashMap String (List Selector) := {}
  unless placement.units.size == unitCount do
    field "units" (throw "resolved placement unit count differs from source")
  let allowed := Std.HashSet.ofList owners
  for (unit, i) in placement.units.zipIdx do
    unless unit.ordinal == i do
      field "units" <| index i <| field "ordinal" <| throw "expected consecutive source-unit ordinals"
    let dest ← match unit.owner with
      | none => pure entry
      | some owner => do
        unless allowed.contains owner do
          field "units" <| index i <| field "owner" <| throw s!"resolved owner {owner} absent from import priority"
        pure (owner ++ ".mjs")
    groups := groups.insert dest (.stmt i :: groups.getD dest [])
  unless order.all groups.contains do
    field "import_order" (throw "resolved import priority includes an owner with no units")
  return { entry, modules := names.map fun name => (name, (groups.getD name []).reverse), order }

/-- Read a selector-only ownership export. The linked checker decides actual evaluation order. -/
def parseResolvedSpec (j : Json) (chunk entry : String) (unitCount : Nat) : Except String Spec := do
  (do resolvedOwnershipSpec (← decodeResolvedOwnership j) chunk entry unitCount).mapError display

end EsmSplit
