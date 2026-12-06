import EsmSplit.ModulePath
import EsmSplit.Plan
import Lean.Data.Json

open Lean

namespace EsmSplit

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
  unless (← j.getObj?).toList.all
      (fun e => ["chunk_id", "source_sha256", "import_order", "units"].contains e.1) do
    throw "unexpected resolved placement field"
  let units ← (← j.getObjValAs? (Array Json) "units").mapM fun unit => do
    let ordinal ← unit.getObjValAs? Nat "ordinal"
    let owner ← unit.getObjVal? "owner"
    let owner ← if owner == .null then pure none else some <$> owner.getStr?
    return { ordinal, owner }
  return { chunk := ← j.getObjValAs? String "chunk_id", owners := ← j.getObjValAs? (List String) "import_order", units }

/-- Check ownership against the actual entry and source-unit census. -/
def resolvedOwnershipSpec (placement : ResolvedOwnership) (chunk entry : String) (unitCount : Nat) : Except String Spec := do
  unless placement.chunk == chunk do
    throw "resolved placement chunk ID differs"
  let owners := placement.owners
  validateModulePaths owners
  let order := owners.map (· ++ ".mjs")
  let names := entry :: order
  validateModulePaths names
  unless names.Nodup do
    throw "duplicate module in resolved placement"
  let mut groups : Std.HashMap String (List Selector) := {}
  unless placement.units.size == unitCount do
    throw "resolved placement unit count differs from source"
  let allowed := Std.HashSet.ofList owners
  for (unit, i) in placement.units.zipIdx do
    unless unit.ordinal == i do
      throw "expected consecutive source-unit ordinals"
    let dest ← match unit.owner with
      | none => pure entry
      | some owner => do
        unless allowed.contains owner do
          throw s!"resolved owner {owner} absent from import priority"
        pure (owner ++ ".mjs")
    groups := groups.insert dest (.stmt i :: groups.getD dest [])
  unless order.all groups.contains do
    throw "resolved import priority includes an owner with no units"
  return { entry, modules := names.map fun name => (name, (groups.getD name []).reverse), order }

/-- Read a selector-only ownership export. The linked checker decides actual evaluation order. -/
def parseResolvedSpec (j : Json) (chunk entry : String) (unitCount : Nat) : Except String Spec := do
  resolvedOwnershipSpec (← decodeResolvedOwnership j) chunk entry unitCount

end EsmSplit
